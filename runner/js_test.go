package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/igorrius/ganglion/pdk"
	"github.com/igorrius/ganglion/runner"
	"github.com/igorrius/ganglion/runner/runnertest"
)

// A JavaScript module passes the suite a WebAssembly one does: the same host
// functions, refusals and limits (R-RUN-21).
func TestJSConformance(t *testing.T) {
	runnertest.Run(t, func(ctx context.Context, source []byte, m runner.Manifest, deps runner.Deps) (runnertest.Instance, error) {
		m.Language = runner.LanguageJS
		return runner.Load(ctx, source, m, deps)
	}, runnertest.JSProbe)
}

func loadJS(t *testing.T, source string, deps runner.Deps) (*runner.Module, error) {
	t.Helper()
	m := runner.Manifest{Name: "js", Version: 1, Language: runner.LanguageJS,
		Limits: runner.Limits{Memory: 16 << 20, Timeout: 2 * time.Second}}
	mod, err := runner.Load(context.Background(), []byte(source), m, deps)
	if err == nil {
		t.Cleanup(func() { _ = mod.Close(context.Background()) })
	}
	return mod, err
}

// runJS is one call of a module whose handle has this body.
func runJS(t *testing.T, body string) (pdk.Output, error) {
	t.Helper()
	mod, err := loadJS(t, "export async function handle(input) {\n"+body+"\n}", runner.Deps{})
	if err != nil {
		t.Fatal(err)
	}
	return mod.Handle(context.Background(), pdk.Input{Trigger: "cron"})
}

func jsResult(t *testing.T, body string) string {
	t.Helper()
	out, err := runJS(t, body)
	if err != nil || !out.OK {
		t.Fatalf("output = %+v, %v, want a result", out, err)
	}
	return string(out.Result)
}

func TestJSSourceIsCheckedAtLoadWithoutRunning(t *testing.T) {
	if _, err := loadJS(t, "export function handle( {", runner.Deps{}); err == nil || !strings.Contains(err.Error(), "SyntaxError") {
		t.Errorf("a broken source loads: %v", err)
	}
	if _, err := loadJS(t, "export const handle = 1;\x00", runner.Deps{}); err == nil {
		t.Error("a source with a NUL byte loads")
	}
	if _, err := loadJS(t, "for (;;);", runner.Deps{}); err != nil {
		t.Errorf("the load ran the source: %v", err)
	}
}

func TestJSFailuresAreTheModules(t *testing.T) {
	for name, tc := range map[string]struct{ source, want string }{
		"no handle":         {"export const x = 1;", "does not export handle"},
		"top level throws":  {"throw new Error('early');", "early"},
		"handle throws":     {"export function handle() { null.x; }", "TypeError"},
		"handle rejects":    {"export async function handle() { throw new Error('late'); }", "late"},
		"throws a string":   {"export function handle() { throw 'plain'; }", "plain"},
		"result is a cycle": {"export function handle() { const a = {}; a.a = a; return a; }", "TypeError"},
		"result is a big":   {"export function handle() { return 1n; }", "TypeError"},
		"imports a file":    {"import x from './other.js'; export function handle() {}", "other.js"},
	} {
		t.Run(name, func(t *testing.T) {
			mod, err := loadJS(t, tc.source, runner.Deps{})
			if err != nil {
				if strings.Contains(err.Error(), tc.want) {
					return // refused at load is as good
				}
				t.Fatal(err)
			}
			out, err := mod.Handle(context.Background(), pdk.Input{Trigger: "cron"})
			if err != nil {
				t.Fatal(err)
			}
			if out.OK || out.Kind != pdk.KindException || !strings.Contains(out.Error, tc.want) {
				t.Fatalf("output = %+v, want module.exception with %q", out, tc.want)
			}
		})
	}
}

// A module reaches no file, whatever it finds of the engine's own objects.
func TestJSReachesNoFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("canary"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	got := jsResult(t, `
		// Two of the names are there; nothing they offer reaches a file.
		const out = [typeof std, typeof os, typeof fetch];
		let modules = 0;
		for (const name of ["qjs:std", "qjs:os", "std", "os"]) {
			let m;
			try { m = await import(name); } catch { continue; }
			modules++;
			for (const path of ["secret.txt", "/secret.txt", "../secret.txt", `+fmt.Sprintf("%q", filepath.Join(dir, "secret.txt"))+`, "/etc/passwd"]) {
				if (m.loadFile?.(path)) out.push("read " + path);
			}
			const made = m.open?.("/made.txt", m.O_WRONLY ? m.O_WRONLY | m.O_CREAT : "w", 0o600);
			if ((typeof made === "number" && made >= 0) || (made !== null && typeof made === "object")) out.push("wrote");
			for (const path of ["/", ".", "", "/made", "made"]) {
				if (m.mkdir?.(path) === 0) out.push("made " + path);
			}
			if (m.readdir?.("/")?.[0]?.length) out.push("listed");
			if (m.getenv?.("PATH")) out.push("environment");
		}
		return [modules, ...out];`)
	if got != `[2,"undefined","undefined","undefined"]` {
		t.Fatalf("the module reached %s", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("the module left files: %v", entries)
	}
}

// A module that breaks its instance ends its own call; the next one runs.
func TestJSHostileModulesEndTheirOwnCall(t *testing.T) {
	for name, body := range map[string]string{
		"recursion":           `const f = (n) => f(n + 1) + 1; return f(0);`,
		"recursion in JSON":   `let a = []; for (let i = 0; i < 1e6; i++) a = [a]; return JSON.stringify(a);`,
		"recursion in a sort": `const f = () => [2, 1].sort(f); return f();`,
		"a deep regexp":       `return /(?:(?:a*)*)*b/.test("a".repeat(100000));`,
		"strings":             `let s = "x"; for (;;) s += s;`,
		"arrays":              `const a = []; for (;;) a.push(new Uint8Array(1 << 16));`,
		"caught allocation":   `const a = []; for (;;) { try { a.push(new Uint8Array(1 << 16)); } catch {} }`,
		"a loop of promises":  `for (;;) await null;`,
		"a promise for ever":  `await new Promise(() => {});`,
	} {
		t.Run(name, func(t *testing.T) {
			started := time.Now()
			out, err := runJS(t, body)
			if err == nil && out.OK {
				t.Fatalf("output = %+v, want a failure", out)
			}
			if err != nil && strings.Contains(err.Error(), "\n") {
				t.Errorf("the error carries a stack: %q", err)
			}
			if took := time.Since(started); took > 8*time.Second {
				t.Errorf("took %v, want it stopped near the 2 s limit", took)
			}
			t.Logf("%v, kind %s", err, out.Kind)
			if got := jsResult(t, `return 1;`); got != "1" {
				t.Fatalf("the next module answered %s", got)
			}
		})
	}
}

// Endless recursion is an exception, and not before a depth honest code needs.
func TestJSRecursionIsARangeError(t *testing.T) {
	got := jsResult(t, `
		let depth = 0;
		const f = () => { depth++; f(); };
		try { f(); } catch (e) { return [e.name, depth > 100]; }`)
	if got != `["RangeError",true]` {
		t.Fatalf("result = %s", got)
	}
}

func TestJSOutOfMemoryIsATrap(t *testing.T) {
	_, err := runJS(t, `const a = []; for (;;) a.push(new Uint8Array(1 << 16));`)
	if err == nil || errors.Is(err, runner.ErrTimeout) || !strings.Contains(err.Error(), "out of memory") {
		t.Fatalf("err = %v, want out of memory", err)
	}
}

// Each call is a fresh instance: nothing is left from the one before.
func TestJSCallsShareNothing(t *testing.T) {
	mod, err := loadJS(t, `let n = 0; export function handle() { globalThis.seen = (globalThis.seen ?? 0) + 1; return [++n, seen]; }`, runner.Deps{})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, err := mod.Handle(context.Background(), pdk.Input{Trigger: "cron"})
		if err != nil || string(out.Result) != "[1,1]" {
			t.Fatalf("output = %+v, %v, want [1,1]", out, err)
		}
	}
}

// A trial's virtual clock is the module's clock.
func TestJSClockIsTheNodes(t *testing.T) {
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	mod, err := loadJS(t, `export function handle() {
		const d = new Date();
		return [d.toISOString(), Date.now() === ganglion.now(), d instanceof Date, new d.constructor().getTime() === Date.now(),
			new Date(0).getTime(), d.getHours(), typeof Date()];
	}`, runner.Deps{Clock: func() time.Time { return at }})
	if err != nil {
		t.Fatal(err)
	}
	out, err := mod.Handle(context.Background(), pdk.Input{Trigger: "cron"})
	if want := `["2030-01-02T03:04:05.000Z",true,true,true,0,3,"string"]`; err != nil || string(out.Result) != want {
		t.Fatalf("output = %s %s, %v, want %s", out.Result, out.Error, err, want)
	}
}

func TestJSKeepsTextWhole(t *testing.T) {
	state := runner.NewMemState()
	m := runner.Manifest{Name: "js", Language: runner.LanguageJS, Capabilities: runner.Capabilities{State: true},
		Limits: runner.Limits{Memory: 16 << 20, Timeout: 2 * time.Second}}
	mod, err := runner.Load(context.Background(), []byte(`export function handle({ payload }) {
		ganglion.state.put("k", payload);
		return ganglion.state.get("k") === payload;
	}`), m, runner.Deps{State: state})
	if err != nil {
		t.Fatal(err)
	}
	text := "a\x00b \"<>&\" світло 🔋\n"
	payload, _ := json.Marshal(text)
	out, err := mod.Handle(context.Background(), pdk.Input{Trigger: "cron", Payload: payload})
	if err != nil || string(out.Result) != "true" {
		t.Fatalf("output = %+v, %v", out, err)
	}
	if got, _ := state.Get("js", "k"); got != text {
		t.Fatalf("state holds %q, want %q", got, text)
	}
}

func TestAManifestNamesOnlyJS(t *testing.T) {
	m, err := runner.ParseManifest([]byte("name: x\nlanguage: js\n"))
	if err != nil || m.Language != runner.LanguageJS {
		t.Fatalf("language = %q, %v", m.Language, err)
	}
	if _, err := runner.ParseManifest([]byte("name: x\nlanguage: python\n")); err == nil {
		t.Fatal("language: python parses")
	}
	if _, err := runner.LoadTool(context.Background(), []byte("export function handle() {}"), []byte("name: x\nlanguage: js\n"), runner.Deps{}); err == nil {
		t.Fatal("a tool module in JavaScript loads")
	}
}
