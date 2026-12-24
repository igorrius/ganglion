package builtin_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/igorrius/ganglion/builder"
	"github.com/igorrius/ganglion/modstore"
	"github.com/igorrius/ganglion/runner"
)

// A JavaScript module the agent wrote in a clean session builds with the real
// builder on a node with no toolchain, answers clean, and installs through one
// window that names the language.
func TestAJavaScriptModuleFromSourceToInstalled(t *testing.T) {
	e := newModuleEnv(t)
	e.m.Builder = builder.NewLocal(nil, builder.DefaultLocalConfig())
	put := func(path, text string) {
		t.Helper()
		if _, err := e.write(t, "demo-reader", path, text); err != nil {
			t.Fatal(err)
		}
	}
	put("manifest.yaml", "language: js\n"+demoManifest)
	put("main.js", "export function handle() {\n  return 1 +;\n}\n")
	res := e.buildNow(t, `{"name":"demo-reader"}`)
	if res.External || !strings.Contains(res.Text, "SyntaxError") || !strings.Contains(res.Text, "main.js:2") || strings.Contains(res.Text, "no diagnostic") {
		t.Fatalf("a syntax error of the agent's own source: outside %v, %s", res.External, res.Text)
	}
	put("main.js", "export function handle() {\n  return { soc: 1 };\n}\n")
	res = e.buildNow(t, `{"name":"demo-reader"}`)
	var ans struct{ Build, Language, Refusal string }
	if err := json.Unmarshal([]byte(res.Text), &ans); err != nil {
		t.Fatal(err)
	}
	if res.External || ans.Language != "js" || ans.Refusal != "" {
		t.Fatalf("outside %v, answer %s", res.External, res.Text)
	}
	c := installCall(ans.Build)
	if q := question(t, e, c); !strings.Contains(q, "version 3, JavaScript, ") {
		t.Fatalf("window:\n%s", q)
	}
	if _, err := e.tool("module.install").Run(t.Context(), pressed(c)); err != nil {
		t.Fatal(err)
	}
	act, err := e.store.ActiveLocal(t.Context())
	if err != nil || len(act) != 1 || runner.LanguageOf(act[0].Manifest) != runner.LanguageJS || act[0].SHA256 != modstore.Digest(act[0].Code, act[0].Manifest) {
		t.Fatalf("active %+v, %v", act, err)
	}
}
