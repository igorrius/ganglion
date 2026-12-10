package pdf_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/pdf"
	"github.com/igorrius/ganglion/sandbox"
	"github.com/igorrius/ganglion/telemetry/telemetrytest"
)

// lender lends the testdata file named by the id, in conversation "c".
type lender struct{ lent, returned int }

func (l *lender) Lend(_ context.Context, conv, id string) (files.Lent, error) {
	if conv != "c" {
		return files.Lent{}, files.ErrNotFound
	}
	dir, _ := filepath.Abs("testdata")
	l.lent++
	return files.Lent{ID: id, Name: id, Dir: dir, Path: filepath.Join(dir, id)}, nil
}

func (l *lender) Return(files.Lent) error { l.returned++; return nil }

// direct runs the argv without a sandbox: the sandbox's own tests cover the
// confinement; here poppler's answers are under test. It records the argv.
type direct struct {
	argv [][]string
	read [][]string
	off  bool
}

func (d *direct) Reading(ctx context.Context, read, argv []string, dir string, _ ...string) (*exec.Cmd, error) {
	if d.off {
		return nil, sandbox.ErrOff
	}
	d.argv, d.read = append(d.argv, argv), append(d.read, read)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	return cmd, nil
}

func needPoppler(t *testing.T) {
	t.Helper()
	for _, p := range []string{pdf.TextProgram, pdf.RenderProgram} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skipf("%s is not installed", p)
		}
	}
}

func TestIsPDFBySignature(t *testing.T) {
	b, _ := os.ReadFile("testdata/text.pdf")
	for name, c := range map[string]struct {
		b    []byte
		want bool
	}{
		"pdf":            {b, true},
		"junk before":    {append([]byte("garbage\n"), b...), true},
		"text named pdf": {[]byte("just text, called invoice.pdf"), false},
		"far away":       {append(bytes.Repeat([]byte{' '}, 2000), "%PDF-1.7"...), false},
		"empty":          {nil, false},
	} {
		if got := pdf.IsPDF(c.b); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// The text comes from the fixed argv, Cyrillic intact, from a copy the
// command may only read; the copy goes back.
func TestTextReadsLatinAndCyrillic(t *testing.T) {
	needPoppler(t)
	rec := telemetrytest.Install(t)
	l, d := &lender{}, &direct{}
	r := pdf.New(l, d)
	text, err := r.Text(context.Background(), "c", "text.pdf")
	if err != nil || !strings.Contains(text, "Total due: 1,234.50 EUR (marker 4471)") || !strings.Contains(text, "\fPage two") {
		t.Fatalf("%q, %v", text, err)
	}
	dir, _ := filepath.Abs("testdata")
	if got := strings.Join(d.argv[0], " "); got != "pdftotext -enc UTF-8 -layout "+filepath.Join(dir, "text.pdf")+" -" || d.read[0][0] != dir {
		t.Fatalf("argv %q, read %v", got, d.read)
	}
	text, err = r.Text(context.Background(), "c", "cyrillic.pdf")
	if err != nil || !strings.Contains(text, "Итого к оплате: 8 900 грн (маркер 5520)") {
		t.Fatalf("%q, %v", text, err)
	}
	if l.lent != 2 || l.returned != 2 {
		t.Fatalf("lent %d, returned %d", l.lent, l.returned)
	}
	if got := rec.Value(t, "ganglion.pdf.runs", map[string]string{"program": "pdftotext", "outcome": "ok"}); got != 2 {
		t.Fatalf("runs = %v", got)
	}
}

func TestAScanHasNoText(t *testing.T) {
	needPoppler(t)
	text, err := pdf.New(&lender{}, &direct{}).Text(context.Background(), "c", "scan.pdf")
	if err != nil || strings.TrimSpace(text) != "" {
		t.Fatalf("%q, %v", text, err)
	}
}

func TestAnEncryptedPDFIsRefused(t *testing.T) {
	needPoppler(t)
	l := &lender{}
	if _, err := pdf.New(l, &direct{}).Text(context.Background(), "c", "encrypted.pdf"); !errors.Is(err, pdf.ErrEncrypted) || l.returned != 1 {
		t.Fatalf("err = %v, returned %d", err, l.returned)
	}
}

// A page renders as a PNG at 100 dpi; a page past the end is ErrNoPage.
func TestPageRendersOnePage(t *testing.T) {
	needPoppler(t)
	d := &direct{}
	r := pdf.New(&lender{}, d)
	png, err := r.Page(context.Background(), "c", "scan.pdf", 1)
	if err != nil || !bytes.HasPrefix(png, []byte("\x89PNG")) {
		t.Fatalf("%d bytes, %v", len(png), err)
	}
	if got := strings.Join(d.argv[0][:8], " "); got != "pdftoppm -r 100 -f 1 -l 1 -png" {
		t.Fatalf("argv %q", got)
	}
	for _, n := range []int{0, 9} {
		if _, err := r.Page(context.Background(), "c", "text.pdf", n); !errors.Is(err, pdf.ErrNoPage) {
			t.Errorf("page %d: %v", n, err)
		}
	}
}

func TestFixedFailures(t *testing.T) {
	missing := func(string) (string, error) { return "", exec.ErrNotFound }
	if _, err := pdf.New(&lender{}, &direct{}, pdf.WithLookPath(missing)).Text(context.Background(), "c", "text.pdf"); !errors.Is(err, pdf.ErrNoProgram) {
		t.Fatalf("no program: %v", err)
	}
	found := func(string) (string, error) { return "/usr/bin/x", nil }
	l := &lender{}
	if _, err := pdf.New(l, &direct{off: true}, pdf.WithLookPath(found)).Text(context.Background(), "c", "text.pdf"); !errors.Is(err, pdf.ErrNoSandbox) || l.returned != 1 {
		t.Fatalf("no sandbox: %v, returned %d", err, l.returned)
	}
	if _, err := pdf.New(&lender{}, &direct{}, pdf.WithLookPath(found)).Text(context.Background(), "other", "text.pdf"); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("other chat: %v", err)
	}
}

// A program that hangs is stopped at the time limit.
func TestTheTimeLimitStopsAProgram(t *testing.T) {
	r := pdf.New(&lender{}, sleeper{}, pdf.WithTimeout(50*time.Millisecond), pdf.WithLookPath(func(string) (string, error) { return "/bin/sleep", nil }))
	if _, err := r.Text(context.Background(), "c", "text.pdf"); !errors.Is(err, pdf.ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
}

type sleeper struct{}

func (sleeper) Reading(ctx context.Context, _, _ []string, _ string, _ ...string) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, "sleep", "5"), nil
}
