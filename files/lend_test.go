package files_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/igorrius/ganglion/files"
)

// A lent copy is the file's bytes under its cleaned name in a fresh folder
// of the lend folder, read-only, gone on Return (ADR-0121).
func TestLendCopiesReadOnlyAndReturnRemoves(t *testing.T) {
	k, ctx := newKit(t, roomy), context.Background()
	it := item("F1", 11)
	it.Name = "../../-rf report (final).zip"
	id, _ := k.store.Record(ctx, it)
	k.rem.data["telegram:F1"] = []byte("PK\x03\x04 bytes")
	lendDir := filepath.Join(t.TempDir(), "lend")
	l, err := files.NewLender(k.store, lendDir)
	if err != nil {
		t.Fatal(err)
	}
	lt, err := l.Lend(ctx, "telegram:user:1", id)
	if err != nil {
		t.Fatal(err)
	}
	if lt.ID != id || lt.Name != "rf_report_final.zip" || filepath.Dir(lt.Dir) != lendDir || lt.Path != filepath.Join(lt.Dir, lt.Name) {
		t.Fatalf("lent %+v", lt)
	}
	if b, err := os.ReadFile(lt.Path); err != nil || string(b) != "PK\x03\x04 bytes" {
		t.Fatalf("copy %q, %v", b, err)
	}
	fi, _ := os.Stat(lt.Path)
	di, _ := os.Stat(lt.Dir)
	if fi.Mode().Perm() != 0o400 || di.Mode().Perm() != 0o500 {
		t.Fatalf("modes %v %v", fi.Mode(), di.Mode())
	}
	if err := l.Return(lt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lt.Dir); !os.IsNotExist(err) {
		t.Fatalf("the lent folder stayed: %v", err)
	}
	if err := l.Return(files.Lent{Dir: "/etc"}); err == nil {
		t.Fatal("Return removed a folder that is not lent")
	}
}

// Only a file of the conversation lends; another chat's id is not found.
func TestLendChecksTheConversation(t *testing.T) {
	k, ctx := newKit(t, roomy), context.Background()
	id, _ := k.store.Record(ctx, item("F1", 5))
	k.rem.data["telegram:F1"] = []byte("hello")
	l, _ := files.NewLender(k.store, filepath.Join(t.TempDir(), "lend"))
	if _, err := l.Lend(ctx, "telegram:user:2", id); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

// Whatever a run left in the lend folder before a restart goes at start,
// read-only folders included.
func TestNewLenderEmptiesTheFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "lend")
	left := filepath.Join(dir, "abc")
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "x.zip"), []byte("x"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(left, 0o500); err != nil {
		t.Fatal(err)
	}
	if _, err := files.NewLender(nil, dir); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("left %v, %v", entries, err)
	}
}

func TestLentName(t *testing.T) {
	long := strings.Repeat("a", 150) + ".tar.gz"
	for name, want := range map[string]string{
		"report.csv":          "report.csv",
		"-rf":                 "rf",
		"../../etc/passwd":    "passwd",
		`..\..\x.exe`:         "x.exe",
		".bashrc":             "file.bashrc",
		"отчёт.pdf":           "file.pdf",
		"Звіт 2026 v2.xlsx":   "2026_v2.xlsx",
		"a b\x00c\nd.txt":     "a_b_c_d.txt",
		long:                  strings.Repeat("a", 100-len(".gz")) + ".gz",
		"":                    "file.zip",
		"archive.":            "archive",
		"x.verylongextension": "x",
	} {
		if got := files.LentName(name, []byte("PK\x03\x04")); got != want {
			t.Errorf("LentName(%q) = %q, want %q", name, got, want)
		}
	}
}
