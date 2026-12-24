package builder

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const jsManifest = "name: m\nversion: 1\nlanguage: js\n"

// A JavaScript build is main.js itself: checked, never run, on a node with no
// toolchain and no build folder.
func TestBuildOfAJavaScriptModuleIsItsSource(t *testing.T) {
	const code = "for (;;);\nexport function handle() {\n  return 1;\n}\n" // would never end if it ran
	fake := &fakeStarter{}
	art, log, err := NewLocal(fake, DefaultLocalConfig()).Build(t.Context(), Source{Name: "m", Dir: source(t, map[string]string{
		"manifest.yaml": jsManifest, "main.js": code, "Cargo.toml": "[package]\n", "README.md": "x"})})
	if err != nil || log != "" {
		t.Fatalf("%v, log %q", err, log)
	}
	if string(art.Code) != code || string(art.Manifest) != jsManifest || art.Language != JS || art.SHA256 != digest([]byte(code), []byte(jsManifest)) {
		t.Fatalf("artifact = %+v", art)
	}
	if len(fake.calls) != 0 {
		t.Fatal("a JavaScript build started a command")
	}
}

func TestJavaScriptBuildRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no main.js":        {map[string]string{"manifest.yaml": jsManifest}, "has no main.js"},
		"a syntax error":    {map[string]string{"manifest.yaml": jsManifest, "main.js": "export function handle() {\n  return 1 +;\n}\n"}, "main.js:2"},
		"over the cap":      {map[string]string{"manifest.yaml": jsManifest, "main.js": "//" + strings.Repeat("x", maxJS)}, "too big"},
		"an import":         {map[string]string{"manifest.yaml": jsManifest, "main.js": "import {\n  a,\n} from './a.js';\n"}, "imports another file"},
		"a bare import":     {map[string]string{"manifest.yaml": jsManifest, "main.js": "import 'left-pad'\n"}, "imports another file"},
		"a re-export":       {map[string]string{"manifest.yaml": jsManifest, "main.js": "export * from \"./a.js\";\n"}, "imports another file"},
		"no language":       {map[string]string{"manifest.yaml": "name: m\n", "main.js": "1;"}, `does not say "language: js"`},
		"another language":  {map[string]string{"manifest.yaml": "name: m\nlanguage: python\n", "main.py": "1"}, "language is unknown"},
		"a NUL in main.js":  {map[string]string{"manifest.yaml": jsManifest, "main.js": "1;\x00"}, "NUL"},
		"a broken manifest": {map[string]string{"manifest.yaml": ":\n\t-", "main.js": "1;"}, "language: js"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := NewLocal(&fakeStarter{}, DefaultLocalConfig()).Build(t.Context(), Source{Name: "m", Dir: source(t, c.files)})
			if err == nil || !strings.Contains(err.Error(), c.want) || errors.Is(err, ErrNoBuilder) {
				t.Fatalf("error = %v, want %q", err, c.want)
			}
		})
	}
}

// Words that only look like an import are not one.
func TestJavaScriptThatOnlyMentionsAnImport(t *testing.T) {
	code := "// import the value from \"the service\"\nexport const from = (x) => x;\nexport function handle() {\n  return from('import');\n}\n"
	if _, _, err := NewLocal(&fakeStarter{}, DefaultLocalConfig()).Build(t.Context(), Source{Name: "m",
		Dir: source(t, map[string]string{"manifest.yaml": jsManifest, "main.js": code})}); err != nil {
		t.Fatal(err)
	}
}

func TestAJavaScriptSourceBehindASymlinkIsRefused(t *testing.T) {
	dir := source(t, map[string]string{"manifest.yaml": jsManifest})
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "main.js")); err != nil {
		t.Fatal(err)
	}
	_, _, err := NewLocal(&fakeStarter{}, DefaultLocalConfig()).Build(t.Context(), Source{Name: "m", Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "plain file") {
		t.Fatalf("error = %v", err)
	}
}

func TestCanAlwaysListsJavaScript(t *testing.T) {
	can, err := NewLocal(&fakeStarter{}, DefaultLocalConfig()).Can(t.Context())
	if err != nil || len(can) != 1 || can[JS] == "" {
		t.Fatalf("can = %v, %v", can, err)
	}
}
