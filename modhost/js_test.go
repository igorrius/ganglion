package modhost_test

import (
	"strings"
	"testing"

	"github.com/igorrius/ganglion/modstore"
	"github.com/igorrius/ganglion/runner/runnertest"
)

// jsVersion is the probe in JavaScript at version n.
func jsVersion(n string) modstore.Build {
	m := "language: js\n" + strings.Replace(probeManifest, "version: 3", "version: "+n, 1)
	return modstore.Build{Module: "local/probe", Code: runnertest.JSProbe, Manifest: []byte(m), Language: "js"}
}

// A JavaScript module is checked and tried as a WebAssembly one is.
func TestAJavaScriptBuildIsCheckedAndTried(t *testing.T) {
	e := newEnv(t)
	b := jsVersion("3")
	if err := e.host.Check(t.Context(), b, nil); err != nil {
		t.Fatal(err)
	}
	rep, err := e.host.Trial(t.Context(), b, []byte("examples:\n  - name: word\n    steps:\n      - trigger: {tool: word}\n"), nil)
	if err != nil || !rep.Passed {
		t.Fatalf("report %+v, %v", rep, err)
	}
	b.Code = []byte("export function handle( {")
	if err := e.host.Check(t.Context(), b, nil); err == nil || !strings.Contains(err.Error(), "does not load") {
		t.Fatalf("a broken source: %v", err)
	}
}

// An edge runs a delivered JavaScript module in place of a WebAssembly one,
// and one whose manifest names a language it does not know, as an edge older
// than JavaScript modules sees them, is refused with the reason while the
// version before it keeps running.
func TestEdgeTakesAJavaScriptModule(t *testing.T) {
	e := newEdgeEnv(t)
	e.apply(told(t, e.core.offer(version(t, probeManifest, "3")), "3"))
	d4 := e.core.offer(jsVersion("4"))
	e.apply(told(t, d4, "4"))
	if a := e.core.said(t); a.Result != modstore.EdgeRunning || a.SHA256 != d4 || e.running(t) != "4" {
		t.Fatalf("actual %+v, running %q", a, e.running(t))
	}
	if res, err := e.call(t, "probe.word"); err != nil || !strings.Contains(res.Text, "tool:word") {
		t.Fatalf("the tool answers %s, %v", res.Text, err)
	}
	vs, err := e.modules.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		if v.SHA256 == d4 && v.State != modstore.StateActive {
			t.Fatalf("version %+v", v)
		}
	}

	unknown := jsVersion("5")
	unknown.Manifest = []byte(strings.Replace(string(unknown.Manifest), "language: js", "language: later", 1))
	d5 := e.core.offer(unknown)
	e.apply(told(t, d5, "5"))
	if a := e.core.said(t); a.Result != modstore.EdgeRefused || a.Desired != d5 || !strings.Contains(a.Reason, "manifest does not load") || e.running(t) != "4" {
		t.Fatalf("actual %+v, running %q", a, e.running(t))
	}
}
