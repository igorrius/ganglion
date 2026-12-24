package modstore_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/igorrius/ganglion/modstore"
)

func jsBuild(code, version string) modstore.Build {
	b := build("local/x", []byte(code), "language: js\n"+strings.Replace(withKey(localManifest), "version: 1", "version: "+version, 1))
	b.Language = "js"
	return b
}

// storedExts are the extensions of the files kept for local/x.
func storedExts(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(filepath.Join(dir, "local", "x"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, filepath.Ext(e.Name()))
	}
	slices.Sort(out)
	return out
}

// A JavaScript version is stored as <digest>.js, survives a restart, replaces
// a WebAssembly one, is rolled back to and goes with its module.
func TestAJavaScriptModuleIsStoredRolledBackAndRemoved(t *testing.T) {
	e := newEnv(t)
	s := e.open(t)
	ctx := context.Background()
	wasm := build("local/x", variant("a"), withKey(localManifest))
	two, three := jsBuild("export const handle = () => 2;", "2"), jsBuild("export const handle = () => 3;", "3")
	for _, b := range []modstore.Build{wasm, two} {
		if o := install(t, s, b); o.Result != modstore.ResultInstalled {
			t.Fatalf("outcome %+v", o)
		}
	}
	if got := storedExts(t, e.dir); !slices.Equal(got, []string{".js", ".wasm", ".yaml", ".yaml"}) {
		t.Fatalf("files %v", got)
	}
	install(t, s, three)
	s = e.open(t)
	active := func() string {
		t.Helper()
		act, err := s.ActiveLocal(ctx)
		if err != nil || len(act) != 1 {
			t.Fatalf("active %+v, %v", act, err)
		}
		return string(act[0].Code)
	}
	if got := active(); got != string(three.Code) {
		t.Fatalf("active code %q", got)
	}
	if o, err := s.Rollback(ctx, "local/x"); err != nil || o.Result != modstore.ResultRolledBack || active() != string(two.Code) {
		t.Fatalf("rollback %+v, %v", o, err)
	}
	if got := storedExts(t, e.dir); !slices.Equal(got, []string{".js", ".yaml"}) {
		t.Fatalf("after the rollback: files %v", got)
	}
	if err := s.RemoveLocal(ctx, "local/x"); err != nil {
		t.Fatal(err)
	}
	if got := storedExts(t, e.dir); len(got) != 0 {
		t.Fatalf("after the removal: files %v", got)
	}
}

// The manifest's language and the code must agree.
func TestPlanRefusesCodeOfAnotherLanguage(t *testing.T) {
	s := newEnv(t).open(t)
	js := jsBuild("1;", "1")
	js.Code = variant("a")
	if p := plan(t, s, js, noOwners); !strings.Contains(p.Refusal, "says JavaScript") {
		t.Fatalf("wasm under a JavaScript manifest: %q", p.Refusal)
	}
	if p := plan(t, s, jsBuild("", "1"), noOwners); !strings.Contains(p.Refusal, "says JavaScript") {
		t.Fatalf("no code: %q", p.Refusal)
	}
	if p := plan(t, s, build("local/x", []byte("1;"), withKey(localManifest)), noOwners); !strings.Contains(p.Refusal, "not a WebAssembly module") {
		t.Fatalf("JavaScript under a manifest that does not say so: %q", p.Refusal)
	}
}
