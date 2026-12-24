package templates_test

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/igorrius/ganglion/pdk"
	"github.com/igorrius/ganglion/runner"
)

// reflexJS is the reflex-js template with one listened cell, a recording
// notify port and a clock the test moves.
type reflexJS struct {
	t       *testing.T
	mod     *runner.Module
	now     time.Time
	state   *runner.MemState
	cells   *runner.MemCells
	verdict runner.NotifyCode
	sent    []string
	tried   int
}

func (r *reflexJS) Notify(_ context.Context, text string) runner.NotifyCode {
	r.tried++
	if r.verdict == runner.NotifySent {
		r.sent = append(r.sent, text)
	}
	return r.verdict
}

func newReflexJS(t *testing.T, config map[string]string) *reflexJS {
	t.Helper()
	src, err := os.ReadFile("reflex-js/main.js")
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile("reflex-js/manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := runner.ParseManifest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	m.ConfigValues = config
	r := &reflexJS{t: t, now: time.Unix(readerNow, 0), state: runner.NewMemState()}
	clock := func() time.Time { return r.now }
	r.cells = runner.NewMemCells(clock)
	r.mod, err = runner.Load(t.Context(), src, m, runner.Deps{State: r.state, Cells: r.cells, Notify: r, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.mod.Close(context.Background()) })
	return r
}

func (r *reflexJS) run(trigger, payload string) {
	r.t.Helper()
	out, err := r.mod.Handle(r.t.Context(), pdk.Input{Trigger: trigger, Payload: json.RawMessage(payload)})
	if err != nil || !out.OK {
		r.t.Fatalf("%s: %+v, %v", trigger, out, err)
	}
}

// set reports the producer's cell and tells the reflex.
func (r *reflexJS) set(value string) {
	r.t.Helper()
	if err := r.cells.Report(r.t.Context(), "producer.value", json.RawMessage(value), ""); err != nil {
		r.t.Fatal(err)
	}
	r.run("cell", `{"cells":["producer.value"],"producer":"producer"}`)
}

func (r *reflexJS) said(want ...string) {
	r.t.Helper()
	if !slices.Equal(r.sent, want) {
		r.t.Fatalf("said %q, want %q", r.sent, want)
	}
	r.sent = nil
}

func TestReflexJSSaysACrossingOnce(t *testing.T) {
	r := newReflexJS(t, nil)
	r.set("30")
	r.set(`"low"`) // not a number: nothing to judge
	r.said()
	r.set("12")
	r.set("11.5")
	r.said("producer.value fell below 30: it is 12")
	r.set("40")
	r.set("9")
	r.said("producer.value fell below 30: it is 9")
	r.run("cell", `{"cells":["other.value"]}`)
	r.said()
}

func TestReflexJSSaysASilentCellOnce(t *testing.T) {
	r := newReflexJS(t, nil)
	r.run("cron", "") // no reading yet
	r.set("50")
	r.now = r.now.Add(60 * time.Minute)
	r.run("cron", "")
	r.said()
	r.now = r.now.Add(time.Minute)
	r.run("cron", "")
	r.run("cron", "")
	r.said("no data for 61 min")
	r.set("51")
	r.now = r.now.Add(2 * time.Hour)
	r.run("cron", "")
	r.said("no data for 120 min")
}

func TestReflexJSSettings(t *testing.T) {
	r := newReflexJS(t, map[string]string{"threshold": "50", "stale_after": "10"})
	r.set("40")
	r.now = r.now.Add(11 * time.Minute)
	r.run("cron", "")
	r.said("producer.value fell below 50: it is 40", "no data for 11 min")

	bad := newReflexJS(t, map[string]string{"threshold": "low", "stale_after": ""})
	bad.set("29")
	bad.now = bad.now.Add(30 * time.Minute)
	bad.run("cron", "")
	bad.said("producer.value fell below 30: it is 29")
}

func TestReflexJSKeepsItsStateWhenAMessageIsRefused(t *testing.T) {
	for _, code := range []runner.NotifyCode{runner.NotifyLimit, runner.NotifyDenied} {
		r := newReflexJS(t, nil)
		r.verdict = code
		r.set("12")
		if _, ok := r.state.Get("reflex-js", "state"); ok || r.tried != 1 {
			t.Fatalf("code %d: the state was stored, or %d tries", code, r.tried)
		}
		r.verdict = runner.NotifySent
		r.set("11")
		r.said("producer.value fell below 30: it is 11")
	}
}

func TestReflexJSStartsAfreshFromABrokenState(t *testing.T) {
	r := newReflexJS(t, nil)
	r.state.Put("reflex-js", "state", "{broken")
	r.set("12")
	r.said("producer.value fell below 30: it is 12")
}

func TestReflexJSTouchesNothingInInitAndHealth(t *testing.T) {
	r := newReflexJS(t, nil)
	r.run("init", "")
	r.run("health", "")
	r.run("event:reading", `{"from":"a.x","event":{"value":1}}`)
	if r.tried != 0 {
		t.Fatal("a message was sent")
	}
}
