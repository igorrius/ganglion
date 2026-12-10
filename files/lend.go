package files

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

// TokenPrefix opens an argument that names a sent file by its id:
// "file:f3k9x2m" (ADR-0121).
const TokenPrefix = "file:"

// maxLentName caps a lent copy's name, in bytes.
const maxLentName = 100

// sniffLen is how many bytes the type of a file without a usable name is
// detected from.
const sniffLen = 512

// Opener opens a file of a conversation by its id (Store.Open).
type Opener interface {
	Open(ctx context.Context, conv, id string) (Opened, error)
}

// Lent is a read-only copy of a sent file in a folder of its own, for one
// sandboxed run (ADR-0121). Dir is the folder the run is granted read on,
// Path the copy inside it.
type Lent struct {
	ID   string // the file's id
	Name string // the copy's cleaned name, as the press shows it
	Dir  string
	Path string
}

// Lender lends sent files to sandboxed runs: host.exec with file:<id>, and
// the node's own runs on a file (pdftotext, ADR-0122). Each copy lives in a
// fresh folder under the lend folder, outside the store, read-only, until
// Return. The lend folder is the node's (R-CMD-8): emptied at start, and
// measured as a place.
type Lender struct {
	open Opener
	dir  string
	out  atomic.Int64
}

// NewLender empties the lend folder dir, or makes it (0700), and returns
// the lender over o. Whatever a run left there before a restart goes.
func NewLender(o Opener, dir string) (*Lender, error) {
	if err := removeAll(dir); err != nil {
		return nil, fmt.Errorf("files: lend: empty %s: %w", dir, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("files: lend: %w", err)
	}
	l := &Lender{open: o, dir: dir}
	l.observe()
	return l, nil
}

// Lend copies file id of conversation conv into a fresh folder under a
// cleaned name with its extension, read-only. Only a file of conv lends:
// another conversation's id is ErrNotFound, as in Store.Open. The errors
// are Open's, and an error writing the copy.
func (l *Lender) Lend(ctx context.Context, conv, id string) (Lent, error) {
	o, err := l.open.Open(ctx, conv, id)
	if err != nil {
		return Lent{}, err
	}
	defer func() { _ = o.Body.Close() }()
	head := make([]byte, sniffLen)
	n, err := io.ReadFull(o.Body, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return Lent{}, fmt.Errorf("files: lend: %w", err)
	}
	head = head[:n]
	dir, err := l.folder()
	if err != nil {
		return Lent{}, err
	}
	lt := Lent{ID: id, Name: LentName(o.File.Name, head), Dir: dir}
	lt.Path = filepath.Join(dir, lt.Name)
	if err := write(lt.Path, io.MultiReader(bytes.NewReader(head), o.Body), o.Size); err != nil {
		_ = removeAll(dir)
		return Lent{}, err
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		_ = removeAll(dir)
		return Lent{}, fmt.Errorf("files: lend: %w", err)
	}
	l.out.Add(1)
	return lt, nil
}

// Return removes a lent copy and its folder. A folder that is already gone
// is no error.
func (l *Lender) Return(lt Lent) error {
	if filepath.Dir(lt.Dir) != l.dir {
		return fmt.Errorf("files: lend: %s is not a lent folder", lt.Dir)
	}
	if err := removeAll(lt.Dir); err != nil {
		return fmt.Errorf("files: lend: return: %w", err)
	}
	l.out.Add(-1)
	return nil
}

// folder makes a fresh folder for one copy.
func (l *Lender) folder() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("files: lend: %w", err)
	}
	dir := filepath.Join(l.dir, hex.EncodeToString(b))
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("files: lend: %w", err)
	}
	return dir, nil
}

// write copies at most size bytes of r into a new file at path, read-only.
func write(path string, r io.Reader, size int64) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	if err != nil {
		return fmt.Errorf("files: lend: %w", err)
	}
	_, err = io.Copy(f, io.LimitReader(r, size))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("files: lend: copy: %w", err)
	}
	return nil
}

// removeAll removes path, its read-only folders made writable first so the
// node can empty them.
func removeAll(path string) error {
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}

// observe reports how many copies are out now (R-OBS-8).
func (l *Lender) observe() {
	m := otel.Meter("ganglion/files")
	_, _ = m.Int64ObservableGauge("ganglion.files.lent",
		metric.WithDescription("Sent files lent to a sandboxed run right now (ADR-0121)."),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			o.Observe(l.out.Load())
			return nil
		}))
}

// LentName is the name a lent copy gets from the sender's name: ASCII
// letters, digits, ".", "-" and "_", every other run of characters one
// "_", at most 100 bytes with the extension kept, never starting with "-"
// or ".". A name whose stem cleans to nothing becomes "file" with its
// extension, or with one from the type detected in head when it has none.
// A name cannot be an option or a path.
func LentName(name string, head []byte) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	ext := cleanRuns(filepath.Ext(name))
	if len(ext) < 2 || len(ext) > maxLentExt || strings.Count(ext, ".") != 1 {
		ext = ""
	}
	stem := strings.TrimLeft(cleanRuns(strings.TrimSuffix(name, filepath.Ext(name))), "-._")
	if stem == "" {
		stem = "file"
		if ext == "" {
			ext = sniffedExt(head)
		}
	}
	if len(stem)+len(ext) > maxLentName {
		stem = stem[:maxLentName-len(ext)]
	}
	return stem + ext
}

// maxLentExt caps the extension a lent copy keeps, its dot included.
const maxLentExt = 16

// cleanRuns keeps the safe characters of s and turns every run of others
// into one "_".
func cleanRuns(s string) string {
	var b strings.Builder
	under := false
	for _, r := range s {
		if r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			b.WriteRune(r)
			under = false
			continue
		}
		if !under {
			b.WriteByte('_')
			under = true
		}
	}
	return strings.Trim(b.String(), "_")
}

// sniffedExts are the extensions of the types a nameless file is told by.
var sniffedExts = map[string]string{
	"application/zip": ".zip", "application/x-gzip": ".gz", "application/pdf": ".pdf", "image/jpeg": ".jpg",
	"image/png": ".png", "image/gif": ".gif", "image/webp": ".webp", "text/plain; charset=utf-8": ".txt",
	"application/x-rar-compressed": ".rar", "audio/mpeg": ".mp3", "video/mp4": ".mp4",
}

// sniffedExt is the extension of the type detected in head, "" for one
// without.
func sniffedExt(head []byte) string {
	return sniffedExts[http.DetectContentType(head)]
}
