package files

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/igorrius/ganglion/transport"
)

// ErrTooBig means the file is over files.max_size: its reported size, or
// what the channel sent, which is cut off there.
var ErrTooBig = errors.New("files: the file is over the size limit")

// ErrUnavailable means the bytes could not be fetched now. Its text is fixed
// so that it can reach a model: what the channel said stays in the error
// chain (errors.Unwrap, errors.As) for a log and never in Error().
var ErrUnavailable = errors.New("files: the file cannot be fetched now")

// fetchError is ErrUnavailable with the channel's error behind it.
type fetchError struct{ cause error }

func (e *fetchError) Error() string { return ErrUnavailable.Error() }

// Unwrap makes errors.Is match ErrUnavailable and the cause.
func (e *fetchError) Unwrap() []error { return []error{ErrUnavailable, e.cause} }

// FetchFunc writes the bytes of a file the channel holds to w, at most limit of
// them: a channel that has more returns ErrTooBig, or just keeps writing and
// the store cuts it off. The channel and ref are those recorded with the
// file. An error other than ErrTooBig and a cancelled context means the
// channel could not give the file.
type FetchFunc func(ctx context.Context, channel, ref string, w io.Writer, limit int64) error

// Limits are the store's bounds (R-FILE-2).
type Limits struct {
	// Keep is how long the bytes stay: the age the janitor removes them at.
	// The store itself does not read it; the composition root hands it to the
	// janitor's place.
	Keep time.Duration
	// MaxSize is the biggest file that is fetched.
	MaxSize int64
	// MaxTotal is the most the folder holds: the oldest bytes go first, before
	// a new file is written.
	MaxTotal int64
}

// Option changes a Store.
type Option func(*Store)

// WithClock sets the clock of the store, for tests.
func WithClock(now func() time.Time) Option { return func(s *Store) { s.now = now } }

// WithLog sets the log eviction is reported to.
func WithLog(l *slog.Logger) Option { return func(s *Store) { s.log = l } }

// Store is the table of received files and the folder of their bytes.
type Store struct {
	db    *sql.DB
	dir   string
	lim   Limits
	fetch FetchFunc
	now   func() time.Time
	log   *slog.Logger
	tel   telemetry
}

// New migrates the table, makes the folder dir (0700) if it is missing and
// returns the store. The bytes are fetched through fetch.
func New(ctx context.Context, db *sql.DB, dir string, lim Limits, fetch FetchFunc, opts ...Option) (*Store, error) {
	if err := migrate(ctx, db); err != nil {
		return nil, fmt.Errorf("files: migrate: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("files: %w", err)
	}
	s := &Store{db: db, dir: dir, lim: lim, fetch: fetch, now: time.Now, log: slog.New(slog.DiscardHandler), tel: newTelemetry()}
	for _, o := range opts {
		o(s)
	}
	return s, nil
}

// Opened is a file's bytes, ready to read. The caller closes Body.
type Opened struct {
	File File
	Size int64 // bytes on disk
	Body io.ReadSeekCloser
}

// Open returns the bytes of file id of conversation conv. A file that was
// not fetched, or whose bytes were removed (by age or by the total cap), is
// fetched now: written to a temporary file in the folder, hashed as it is
// written, cut at MaxSize, then renamed to its digest. The errors are
// ErrNotFound, ErrTooBig, ErrUnavailable and the context's. A file whose
// reported size is over MaxSize is ErrTooBig without a fetch.
func (s *Store) Open(ctx context.Context, conv, id string) (Opened, error) {
	f, err := s.Get(ctx, conv, id)
	if err != nil {
		return Opened{}, err
	}
	if f.Size > s.lim.MaxSize {
		return Opened{}, ErrTooBig
	}
	if o, ok := s.onDisk(f); ok {
		return o, nil
	}
	digest, err := s.download(ctx, f)
	if err != nil {
		return Opened{}, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE files SET digest = ?, fetched_ms = ? WHERE id = ?`, digest, s.now().UnixMilli(), f.ID); err != nil {
		return Opened{}, fmt.Errorf("files: open: %w", err)
	}
	f.Digest, f.Fetched = digest, s.now().UTC()
	o, ok := s.onDisk(f)
	if !ok {
		return Opened{}, fmt.Errorf("files: open: %w", ErrUnavailable) // removed between the rename and now
	}
	return o, nil
}

// onDisk opens the bytes under the file's digest; false when there is none.
func (s *Store) onDisk(f File) (Opened, bool) {
	if f.Digest == "" {
		return Opened{}, false
	}
	fh, err := os.Open(s.path(f.Digest))
	if err != nil {
		return Opened{}, false
	}
	info, err := fh.Stat()
	if err != nil {
		_ = fh.Close()
		return Opened{}, false
	}
	return Opened{File: f, Size: info.Size(), Body: fh}, true
}

// path is where the bytes of digest live. A digest is hex that this package
// computed: no outside text reaches the path.
func (s *Store) path(digest string) string { return filepath.Join(s.dir, digest) }

// download fetches the file into a temporary file, makes room first, and
// renames the result to its digest, which it returns.
func (s *Store) download(ctx context.Context, f File) (string, error) {
	if err := s.makeRoom(ctx, f.Size); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(s.dir, ".fetch-*")
	if err != nil {
		return "", fmt.Errorf("files: fetch: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone after the rename; the leftover of a failure otherwise
	h := sha256.New()
	err = s.copyIn(ctx, f, io.MultiWriter(tmp, h))
	if cerr := tmp.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("files: fetch: %w", cerr)
	}
	if err != nil {
		s.tel.fetched(ctx, outcomeOf(err))
		return "", err
	}
	digest := hex.EncodeToString(h.Sum(nil))
	now := s.now()
	if err := os.Chtimes(tmp.Name(), now, now); err != nil {
		return "", fmt.Errorf("files: fetch: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path(digest)); err != nil {
		return "", fmt.Errorf("files: fetch: %w", err)
	}
	s.tel.fetched(ctx, outcomeOK)
	return digest, nil
}

// copyIn asks the channel for the bytes through a writer that stops at
// MaxSize. The error is ErrTooBig, the context's, or ErrUnavailable.
func (s *Store) copyIn(ctx context.Context, f File, w io.Writer) error {
	cw := &capWriter{w: w, left: s.lim.MaxSize}
	err := s.fetch(ctx, f.Channel, f.ChannelRef, cw, s.lim.MaxSize)
	switch {
	case cw.over || errors.Is(err, ErrTooBig) || errors.Is(err, transport.ErrFileTooBig):
		return ErrTooBig
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("files: fetch: %w", ctx.Err())
	}
	return &fetchError{cause: err}
}

// outcomeOf is the metric label of a failed fetch.
func outcomeOf(err error) outcome {
	if errors.Is(err, ErrTooBig) {
		return outcomeTooBig
	}
	return outcomeUnavailable
}

// capWriter passes at most left bytes on and fails at the first one over.
type capWriter struct {
	w    io.Writer
	left int64
	over bool
}

func (c *capWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > c.left {
		c.over = true
		return 0, ErrTooBig
	}
	c.left -= int64(len(p))
	return c.w.Write(p)
}

// makeRoom removes the oldest bytes until what the folder holds and incoming
// fit MaxTotal. Rows stay: a file whose bytes went is fetched again when it
// is opened.
func (s *Store) makeRoom(ctx context.Context, incoming int64) error {
	list, total, err := s.stored()
	if err != nil {
		return err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.Before(list[j].mod) })
	var files, freed int64
	for _, e := range list {
		if total+incoming <= s.lim.MaxTotal {
			break
		}
		if err := os.Remove(filepath.Join(s.dir, e.name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("files: evict: %w", err)
		}
		total, files, freed = total-e.size, files+1, freed+e.size
	}
	if files > 0 {
		s.tel.evict(ctx, files, freed)
		s.log.InfoContext(ctx, "files: evicted the oldest bytes", "files", files, "bytes", freed)
	}
	return nil
}

// entry is one file of the folder.
type entry struct {
	name string
	size int64
	mod  time.Time
}

// stored lists the files that hold a digest's bytes and the total of the
// whole folder. Temporary files of fetches under way count in the total but
// are never removed here.
func (s *Store) stored() (list []entry, total int64, err error) {
	des, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, 0, fmt.Errorf("files: %w", err)
	}
	for _, d := range des {
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue // gone meanwhile, or not ours
		}
		total += info.Size()
		if isDigest(d.Name()) {
			list = append(list, entry{d.Name(), info.Size(), info.ModTime()})
		}
	}
	return list, total, nil
}

// isDigest reports whether name is a SHA-256 in lower-case hex.
func isDigest(name string) bool {
	if len(name) != 2*sha256.Size {
		return false
	}
	for _, c := range name {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
