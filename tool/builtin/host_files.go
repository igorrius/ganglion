package builtin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/internal/text"
)

// Lender lends a sent file to one command as a read-only copy
// (files.Lender, ADR-0121).
type Lender interface {
	Lend(ctx context.Context, conv, id string) (files.Lent, error)
	Return(lt files.Lent) error
}

// FileNames finds a sent file of a conversation, for its name in a press
// (files.Store).
type FileNames interface {
	Get(ctx context.Context, conv, id string) (files.File, error)
}

// NoLending is the Lender and FileNames of a node with no file store: no
// file is found, so a command with file:<id> is refused.
type NoLending struct{}

// Lend implements Lender.
func (NoLending) Lend(context.Context, string, string) (files.Lent, error) {
	return files.Lent{}, files.ErrNotFound
}

// Return implements Lender.
func (NoLending) Return(files.Lent) error { return nil }

// Get implements FileNames.
func (NoLending) Get(context.Context, string, string) (files.File, error) {
	return files.File{}, files.ErrNotFound
}

// WithLending lets host.exec take file:<id> arguments: l lends the files,
// names gives their names to the press, log hears a copy that was not
// removed.
func WithLending(l Lender, names FileNames, log *slog.Logger) HostExecOption {
	return func(h *HostExec) { h.lender, h.names, h.lendLog = l, names, log }
}

// fileToken is a whole argument that names a sent file by its id.
var fileToken = regexp.MustCompile(`^` + files.TokenPrefix + `(f[0-9a-z]{7})$`)

// maxShownName caps a file's name in a press, in runes.
const maxShownName = 80

// fileIDs are the ids argv names as whole file:<id> arguments, each once,
// in order.
func fileIDs(argv []string) []string {
	var out []string
	for _, a := range argv {
		if m := fileToken.FindStringSubmatch(a); m != nil && !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

// lend lends every file argv names and returns argv with each file:<id>
// replaced by its copy's path. The class was decided from argv as written,
// so the token never changes it (ADR-0121). On an error nothing stays lent.
func (h *HostExec) lend(ctx context.Context, conv string, argv []string) ([]string, []files.Lent, error) {
	ids := fileIDs(argv)
	if len(ids) == 0 {
		return argv, nil, nil
	}
	byID := map[string]files.Lent{}
	var lent []files.Lent
	for _, id := range ids {
		lt, err := h.lender.Lend(ctx, conv, id)
		if err != nil {
			h.giveBack(lent)
			return nil, nil, lendError(ctx, id, err)
		}
		byID[id], lent = lt, append(lent, lt)
	}
	out := make([]string, len(argv))
	for i, a := range argv {
		out[i] = a
		if m := fileToken.FindStringSubmatch(a); m != nil {
			out[i] = byID[m[1]].Path
		}
	}
	return out, lent, nil
}

// giveBack removes lent copies; a failure is logged, and the lend folder
// is emptied at the next start anyway.
func (h *HostExec) giveBack(lent []files.Lent) {
	for _, lt := range lent {
		if err := h.lender.Return(lt); err != nil {
			h.lendLog.Warn("host.exec: a lent file was not removed", "err", err)
		}
	}
}

// folders are the lent copies' folders, which the command may read.
func folders(lent []files.Lent) []string {
	out := make([]string, len(lent))
	for i, lt := range lent {
		out[i] = lt.Dir
	}
	return out
}

// lendError is the model's fixed text for a file that could not be lent,
// as file.read words it; a cancelled call stays cancelled.
func lendError(ctx context.Context, id string, err error) error {
	at := "host.exec: " + files.TokenPrefix + id + ": "
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, files.ErrNotFound):
		return errors.New(at + "no such file in this conversation")
	case errors.Is(err, files.ErrTooBig):
		return errors.New(at + "the file is over the size limit and is not fetched")
	case errors.Is(err, files.ErrUnavailable):
		return errors.New(at + "the file cannot be fetched now, try later")
	}
	return errors.New(at + "the file cannot be lent now, try later")
}

// named is the command as a press shows it, followed by the name of each
// sent file it names: `file:<id>` = `<name>` (ADR-0121). A name is the
// sender's text: shown escaped and capped. A file not found shows no name.
func (h *HostExec) named(ctx context.Context, conv string, argv []string) string {
	out := shown(argv...)
	var names []string
	for _, id := range fileIDs(argv) {
		f, err := h.names.Get(ctx, conv, id)
		if err != nil {
			continue
		}
		names = append(names, fmt.Sprintf("%s = %s", shown(files.TokenPrefix+id), shown(text.Truncate(f.Name, maxShownName))))
	}
	if len(names) == 0 {
		return out
	}
	return out + " (" + strings.Join(names, ", ") + ")"
}
