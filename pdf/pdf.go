// Package pdf reads a PDF someone sent to the agent with poppler, in the
// command sandbox: its text with pdftotext, one page as a picture with
// pdftoppm (R-FILE-16..19, ADR-0122). The PDF is a hostile parser's input,
// so the programs run on a read-only lent copy (files.Lender, ADR-0121),
// with no node environment, data directory or secrets, under a time limit
// and an output cap, with an argv the node chooses.
package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/internal/procgroup"
	"github.com/igorrius/ganglion/sandbox"
)

// Programs, as host.stats looks them up.
const (
	TextProgram   = "pdftotext"
	RenderProgram = "pdftoppm"
	// Package is what installs both on Debian and Ubuntu.
	Package = "poppler-utils"
)

const (
	// maxText caps the extracted text; the rest is cut.
	maxText = 4 << 20
	// maxPage caps a rendered page's PNG; a larger one is refused.
	maxPage = 32 << 20
	// maxStderr is what is kept of a program's error output, to tell an
	// encrypted file or a page out of range.
	maxStderr = 4 << 10
	// dpi is the resolution a page is rendered at.
	dpi = 100
	// signatureWithin is how far into the file the "%PDF-" header may be:
	// readers accept junk before it.
	signatureWithin = 1024
	// waitDelay is how long a program's output may stay open after it exited.
	waitDelay = 2 * time.Second
)

// Errors of Text and Page; the tools turn them into fixed texts.
var (
	ErrEncrypted = errors.New("pdf: the PDF is encrypted and needs a password")
	ErrNoProgram = errors.New("pdf: the program is not installed on this machine")
	ErrNoSandbox = errors.New("pdf: the command sandbox is off on this machine")
	ErrNoPage    = errors.New("pdf: the PDF has no such page")
	ErrTimeout   = errors.New("pdf: the program took too long")
	ErrTooLarge  = errors.New("pdf: the page is too large")
	ErrFailed    = errors.New("pdf: the program could not read the PDF")
)

// IsPDF reports whether b, a file's first bytes, is a PDF: "%PDF-" within
// its first kilobyte. The bytes decide, never the name or the claimed type.
func IsPDF(b []byte) bool {
	return bytes.Contains(b[:min(len(b), signatureWithin)], []byte("%PDF-"))
}

// Lender lends a sent file as a read-only copy (files.Lender).
type Lender interface {
	Lend(ctx context.Context, conv, id string) (files.Lent, error)
	Return(lt files.Lent) error
}

// Starter makes a sandboxed command that may read the folders of read
// (sandbox.Sandbox.Reading).
type Starter interface {
	Reading(ctx context.Context, read, argv []string, dir string, env ...string) (*exec.Cmd, error)
}

// LookPathFunc finds a program (exec.LookPath).
type LookPathFunc func(name string) (string, error)

// Option changes a Reader.
type Option func(*Reader)

// WithTimeout sets how long one program may run; the default is 30 s.
func WithTimeout(d time.Duration) Option { return func(r *Reader) { r.timeout = d } }

// WithLookPath sets how a program is found, for tests.
func WithLookPath(f LookPathFunc) Option { return func(r *Reader) { r.look = f } }

// Reader runs poppler on sent PDFs.
type Reader struct {
	lend    Lender
	start   Starter
	look    LookPathFunc
	timeout time.Duration
	now     func() time.Time
	in      instruments
}

// New returns a reader that lends through l and runs in s.
func New(l Lender, s Starter, opts ...Option) *Reader {
	r := &Reader{lend: l, start: s, look: exec.LookPath, timeout: 30 * time.Second, now: time.Now, in: newInstruments()}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Text is the text of file id of conversation conv, as pdftotext lays it
// out, pages split by form feeds, cut at 4 MB. An empty text means a PDF
// without a text layer, such as a scan. The errors are the store's (as
// files.Store.Open's) and this package's.
func (r *Reader) Text(ctx context.Context, conv, id string) (string, error) {
	out, err := r.run(ctx, conv, id, TextProgram, maxText, true, func(path string) []string {
		return []string{TextProgram, "-enc", "UTF-8", "-layout", path, "-"}
	})
	return string(out), err
}

// Page is page n (from 1) of file id of conversation conv as a PNG at 100
// dpi. The errors are Text's, ErrNoPage and ErrTooLarge.
func (r *Reader) Page(ctx context.Context, conv, id string, n int) ([]byte, error) {
	if n < 1 {
		return nil, ErrNoPage
	}
	p := strconv.Itoa(n)
	return r.run(ctx, conv, id, RenderProgram, maxPage, false, func(path string) []string {
		return []string{RenderProgram, "-r", strconv.Itoa(dpi), "-f", p, "-l", p, "-png", path}
	})
}

// run lends the file and runs the argv argv makes of the copy's path, in
// the sandbox, reading the copy's folder only; the copy goes back after.
func (r *Reader) run(ctx context.Context, conv, id, program string, limit int, cut bool, argv func(string) []string) ([]byte, error) {
	start := r.now()
	out, err := r.runLent(ctx, conv, id, program, limit, cut, argv)
	r.observe(ctx, program, outcomeOf(err), r.now().Sub(start))
	return out, err
}

func (r *Reader) runLent(ctx context.Context, conv, id, program string, limit int, cut bool, argv func(string) []string) ([]byte, error) {
	if _, err := r.look(program); err != nil {
		return nil, ErrNoProgram
	}
	lt, err := r.lend.Lend(ctx, conv, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.lend.Return(lt) }()
	return r.exec(ctx, lt, argv(lt.Path), limit, cut)
}

// exec runs argv in its own process group under the time limit and reads
// at most limit bytes of its output: past it the output is cut when cut,
// else refused.
func (r *Reader) exec(ctx context.Context, lt files.Lent, argv []string, limit int, cut bool) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	cmd, err := r.start.Reading(cctx, []string{lt.Dir}, argv, lt.Dir)
	if errors.Is(err, sandbox.ErrOff) {
		return nil, ErrNoSandbox
	}
	if err != nil {
		return nil, fmt.Errorf("pdf: %w", err)
	}
	stdout, stderr := &capped{max: limit}, &capped{max: maxStderr}
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = stdout, stderr, waitDelay
	procgroup.Own(cmd)
	err = cmd.Start()
	sandbox.Release(cmd)
	if err == nil {
		err = cmd.Wait()
	}
	procgroup.Kill(cmd)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case cctx.Err() != nil:
		return nil, ErrTimeout
	case err != nil:
		return nil, failure(stderr.String())
	case stdout.over && !cut:
		return nil, ErrTooLarge
	}
	return stdout.Bytes(), nil
}

// failure tells from a program's error output why it failed.
func failure(stderr string) error {
	switch {
	case strings.Contains(stderr, "Incorrect password"):
		return ErrEncrypted
	case strings.Contains(stderr, "Wrong page range"):
		return ErrNoPage
	}
	return ErrFailed
}

// capped keeps at most max bytes written to it and drops the rest, so a
// program never blocks on a full pipe.
type capped struct {
	bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	room := c.max - c.Len()
	if len(p) > room {
		c.over = true
	}
	if room > 0 {
		c.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

var _ io.Writer = (*capped)(nil)
