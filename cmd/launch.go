package cmd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/igorrius/ganglion/internal/buildinfo"
	"github.com/igorrius/ganglion/sqlitedb"
	"github.com/igorrius/ganglion/update"
)

// releasesDir is the folder of the node's core releases beside the
// database at db. ok is false when the node has none: a database in memory
// or no state.json, which is a node that never updated. The folder is
// never created here.
func releasesDir(db string) (dir string, ok bool) {
	dir, ok = update.DirFor(db)
	return dir, ok && update.HasState(dir)
}

// imageVersion is this binary's version, which the launcher and the
// dispatcher compare with the active release (ADR-0102); tests replace it.
var imageVersion = func() string { return buildinfo.Read().Version }

// selfPath is this process's executable, symlinks resolved.
func selfPath() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	return self, nil
}

// handedImage is the version of the image's own binary as this process
// sees it: what the image handed down in the environment when it started
// this process as a release, else this binary's own version (ADR-0124).
func handedImage(getenv func(string) string) string {
	if v := getenv(update.ImageVersionEnv); v != "" {
		return v
	}
	return imageVersion()
}

// imageEnv is the entry the image's binary adds to the environment of the
// release it starts, so the release knows its image's version.
func imageEnv(getenv func(string) string) []string {
	return []string{update.ImageVersionEnv + "=" + handedImage(getenv)}
}

// runningImageVersion is the image's version for the node that starts now:
// the one the image handed down; this binary's own when it is the image's
// binary; "" when it is a stored release that no image told, which is an
// image older than ADR-0124 (R-UPD-10).
func runningImageVersion(db string, getenv func(string) string) string {
	if v := getenv(update.ImageVersionEnv); v != "" {
		return v
	}
	if self, err := selfPath(); err == nil && runsFromRelease(db, self) {
		return ""
	}
	return imageVersion()
}

// runsFromRelease reports whether the executable self is a file under the
// releases folder of the node whose database is db.
func runsFromRelease(db, self string) bool {
	dir, ok := releasesDir(db)
	if !ok {
		return false
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	rel, err := filepath.Rel(dir, self)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// launch is the first step of `run`: it moves the process onto the active
// release, or back to the previous one (R-UPD-4, R-UPD-5). It returns when
// this process is the one to run. Its own failure never stops the node:
// the line goes to errOut and the node runs as it is, the floor.
func launch(ctx context.Context, db string, errOut io.Writer) {
	dir, ok := releasesDir(db)
	if !ok {
		return
	}
	if err := runLauncher(ctx, dir, db, errOut); err != nil {
		_, _ = fmt.Fprintf(errOut, "update: the launcher failed; starting this binary as it is: %v\n", err)
	}
}

func runLauncher(ctx context.Context, dir, db string, errOut io.Writer) error {
	store, err := update.Open(dir)
	if err != nil {
		return err
	}
	self, err := selfPath()
	if err != nil {
		return err
	}
	return update.Launcher{Store: store, DB: db, Self: self, Image: imageVersion(), Migrations: migrations,
		Exec: execBinary, Env: imageEnv(os.Getenv), Log: errOut}.Launch(ctx)
}

// cleanStop takes back the start attempt of the running version after a
// restart it was asked to make (ADR-0046). It never fails the stop.
func cleanStop(db string, in buildinfo.Info, errOut io.Writer) {
	dir, ok := releasesDir(db)
	if !ok {
		return
	}
	store, err := update.Open(dir)
	if err == nil {
		err = store.CleanStop(in.Version)
	}
	if err != nil && !errors.Is(err, update.ErrBusy) {
		_, _ = fmt.Fprintf(errOut, "update: the start attempt was not taken back: %v\n", err)
	}
}

// migrations lists the migrations the database file at path has applied,
// as "component:version", read-only so a running node's file is not
// touched. A database without the table has none.
func migrations(ctx context.Context, path string) ([]string, error) {
	db, err := sqlitedb.OpenReadOnly(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'`).Scan(&n); err != nil || n == 0 {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT component, version FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	return scanMigrations(rows)
}

func scanMigrations(rows *sql.Rows) ([]string, error) {
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var component string
		var version int64
		if err := rows.Scan(&component, &version); err != nil {
			return nil, err
		}
		out = append(out, fmt.Sprintf("%s:%d", component, version))
	}
	return out, rows.Err()
}

// withEnv is base with the "NAME=value" entries of set over it: an entry of
// base with the same name is replaced, not repeated.
func withEnv(base, set []string) []string {
	names := make(map[string]bool, len(set))
	for _, e := range set {
		name, _, _ := strings.Cut(e, "=")
		names[name] = true
	}
	out := make([]string, 0, len(base)+len(set))
	for _, e := range base {
		if name, _, _ := strings.Cut(e, "="); !names[name] {
			out = append(out, e)
		}
	}
	return append(out, set...)
}
