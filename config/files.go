package config

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/transport/telegram"
	"github.com/samber/do/v2"
)

// filesTempPrefix names the folder of a node that keeps nothing on disk; the
// janitor sweeps it with the other temporary leftovers.
const filesTempPrefix = "ganglion-files-"

// lendTempPrefix names the lend folder of a node that keeps nothing on disk.
const lendTempPrefix = "ganglion-lend-"

// FileFetch provides the function that fetches a received file's bytes from
// its channel (R-FILE-2). It selects the implementation.
func FileFetch() do.Provider[files.FetchFunc] {
	return choose[files.FetchFunc](telegramOn, fetchTelegram, fetchUnavailable)
}

// TelegramFileFetch is the fetch of a node with the Telegram transport: a
// file Telegram sent is fetched through it; any other channel's is
// unavailable. The transport is taken at the first fetch, from the root
// scope, not when the function is built: the store is wanted by the agent's
// tools, and the transport by the agent's commands, so taking it here would
// be a cycle, and the scope a provider gets carries the invoker chain of its
// build, which a later lookup would read as one too.
func TelegramFileFetch() do.Provider[files.FetchFunc] {
	return func(i do.Injector) (files.FetchFunc, error) {
		root := i.RootScope()
		return func(ctx context.Context, channel, ref string, w io.Writer, limit int64) error {
			if channel != telegram.Name {
				return files.ErrUnavailable
			}
			tr, err := do.Invoke[*telegram.Transport](root)
			if err != nil {
				return fmt.Errorf("config: telegram transport for a file: %w", err)
			}
			return tr.FetchFile(ctx, ref, w, limit)
		}, nil
	}
}

// NoFileFetch is the fetch of a node whose channels cannot give a file's
// bytes: every file is unavailable.
func NoFileFetch() do.Provider[files.FetchFunc] {
	return func(do.Injector) (files.FetchFunc, error) {
		return func(context.Context, string, string, io.Writer, int64) error { return files.ErrUnavailable }, nil
	}
}

// filesDir is the folder of the received files' bytes: files/ beside the
// database, as an absolute path. A node with no database file keeps them in a
// temporary folder.
func filesDir(b Bootstrap) (string, error) {
	if b.DB == "" || b.DB == memoryDB {
		return os.MkdirTemp("", filesTempPrefix)
	}
	return filepath.Abs(filepath.Join(filepath.Dir(b.DB), "files"))
}

// lendDir is the folder a sent file is lent to a command in: lend/ beside
// the database, outside the store, as an absolute path (ADR-0121). A node
// with no database file lends in a temporary folder.
func lendDir(b Bootstrap) (string, error) {
	if b.DB == "" || b.DB == memoryDB {
		return os.MkdirTemp("", lendTempPrefix)
	}
	return filepath.Abs(filepath.Join(filepath.Dir(b.DB), "lend"))
}

// Lender provides the lending of sent files to sandboxed runs, over the
// store, in the lend folder emptied at start (ADR-0121).
func Lender() do.Provider[*files.Lender] {
	return func(i do.Injector) (*files.Lender, error) {
		dir, err := lendDir(do.MustInvoke[Bootstrap](i))
		if err != nil {
			return nil, err
		}
		return files.NewLender(do.MustInvoke[*files.Store](i), dir)
	}
}

// Files provides the store of received files over the database and its
// folder, with the limits of the files: section.
func Files() do.Provider[*files.Store] {
	return func(i do.Injector) (*files.Store, error) {
		b := do.MustInvoke[Bootstrap](i)
		dir, err := filesDir(b)
		if err != nil {
			return nil, err
		}
		s := b.Settings.Files
		lim := files.Limits{Keep: time.Duration(s.Keep), MaxSize: int64(s.MaxSize), MaxTotal: int64(s.MaxTotal)}
		return files.New(do.MustInvoke[Startup](i), do.MustInvoke[Database](i).DB, dir, lim,
			do.MustInvoke[files.FetchFunc](i), files.WithLog(do.MustInvoke[*slog.Logger](i)))
	}
}
