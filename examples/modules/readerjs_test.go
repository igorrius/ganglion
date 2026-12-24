package templates_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/igorrius/ganglion/pdk"
	"github.com/igorrius/ganglion/runner"
)

const readerNow = 1_793_000_000 // Mon, 26 Oct 2026 07:33:20 GMT

// readerJS is the reader-js template on a fake service and a clock the test
// moves.
type readerJS struct {
	t       *testing.T
	mod     *runner.Module
	now     int64
	secrets map[string]string
	state   *runner.MemState
	cells   *runner.MemCells

	status     int
	retryAfter string
	body       string
	requests   []*http.Request
}

func (r *readerJS) RoundTrip(req *http.Request) (*http.Response, error) {
	r.requests = append(r.requests, req)
	h := http.Header{}
	if r.retryAfter != "" {
		h.Set("Retry-After", r.retryAfter)
	}
	return &http.Response{StatusCode: r.status, Header: h, Body: io.NopCloser(strings.NewReader(r.body)), Request: req}, nil
}

// newReaderJS is a reader whose service answers a reading three minutes old.
func newReaderJS(t *testing.T) *readerJS {
	t.Helper()
	return readerJSWith(t, map[string]string{"station": "a1"})
}

func readerJSWith(t *testing.T, config map[string]string) *readerJS {
	t.Helper()
	src, err := os.ReadFile("reader-js/main.js")
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile("reader-js/manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := runner.ParseManifest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	m.ConfigValues = config
	r := &readerJS{t: t, now: readerNow, secrets: map[string]string{"API_TOKEN": "token-1"}, state: runner.NewMemState()}
	clock := func() time.Time { return time.Unix(r.now, 0) }
	r.cells = runner.NewMemCells(clock)
	r.answer(200, "", reading(readerNow-180, 21.5))
	r.mod, err = runner.Load(t.Context(), src, m, runner.Deps{
		Secrets: func(name string) (string, bool) { v, ok := r.secrets[name]; return v, ok },
		State:   r.state, Cells: r.cells, Clock: clock, HTTP: &http.Client{Transport: r},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.mod.Close(context.Background()) })
	return r
}

func reading(ts int64, value float64) string {
	return fmt.Sprintf(`{"ts":%d,"value":%g,"online":true,"note":"ignored"}`, ts, value)
}

func (r *readerJS) answer(status int, retryAfter, body string) {
	r.status, r.retryAfter, r.body = status, retryAfter, body
}

func (r *readerJS) run(trigger string) pdk.Output {
	r.t.Helper()
	out, err := r.mod.Handle(r.t.Context(), pdk.Input{Trigger: trigger})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *readerJS) ok(trigger string) string {
	r.t.Helper()
	out := r.run(trigger)
	if !out.OK {
		r.t.Fatalf("%s: %+v", trigger, out)
	}
	return string(out.Result)
}

func (r *readerJS) fails(trigger, kind, text string) {
	r.t.Helper()
	if out := r.run(trigger); out.OK || out.Kind != kind || !strings.Contains(out.Error, text) {
		r.t.Fatalf("%s: %+v, want %s with %q", trigger, out, kind, text)
	}
}

func (r *readerJS) kept(key string) string {
	v, _ := r.state.Get("reader-js", key)
	return v
}

func (r *readerJS) cell(name string) string { return string(r.cells.Values()["reader-js."+name]) }

func TestReaderJSReportsTheCells(t *testing.T) {
	r := newReaderJS(t)
	r.ok("cron")
	if r.cell("value") != "21.5" || r.cell("online") != "true" {
		t.Fatalf("cells %v", r.cells.Values())
	}
	var sample map[string]any
	if err := json.Unmarshal([]byte(r.cell("sample")), &sample); err != nil || len(sample) != 3 || sample["ts"] != float64(readerNow-180) {
		t.Fatalf("sample %v, %v", sample, err)
	}
	req := r.requests[0]
	if req.URL.String() != "https://api.example.com/v1/stations/a1/latest" || req.Header.Get("Authorization") != "Bearer token-1" {
		t.Fatalf("request %s %v", req.URL, req.Header)
	}
}

func TestReaderJSWaitsOutA429(t *testing.T) {
	r := newReaderJS(t)
	r.ok("cron")
	r.answer(429, "120", "{}")
	r.ok("cron")
	made := len(r.requests)
	r.now += 119
	r.ok("cron")
	if got := r.ok("tool:status"); !strings.Contains(got, `"fresh":false`) {
		t.Fatalf("status %s", got)
	}
	if len(r.requests) != made {
		t.Fatal("a request was made within Retry-After")
	}
	r.now++
	r.answer(200, "", reading(r.now-20, 22))
	r.ok("cron")
	if len(r.requests) != made+1 || r.cell("value") != "22" {
		t.Fatalf("%d requests, value %s", len(r.requests), r.cell("value"))
	}
}

func TestReaderJSReadsRetryAfter(t *testing.T) {
	r := newReaderJS(t)
	for header, wait := range map[string]int64{
		"120": 120, "": 60, "soon": 60, "-5": 60, "99999999": 86400, "0": 0,
		"Mon, 26 Oct 2026 07:35:20 GMT": 120, "Mon, 26 Oct 2026 07:00:00 GMT": 0, "Mon, 99 Xyz 2026 07:35:20 GMT": 60,
	} {
		r.state.Put("reader-js", "not_before", "")
		r.answer(429, header, "{}")
		r.ok("cron")
		if got := r.kept("not_before"); got != strconv.FormatInt(readerNow+wait, 10) {
			t.Errorf("Retry-After %q: not before %s, want now + %d", header, got, wait)
		}
	}
}

func TestReaderJSReportsAStaleEpisodeOnce(t *testing.T) {
	r := newReaderJS(t)
	r.answer(200, "", reading(readerNow-21*60, 21.5))
	r.fails("cron", "stale", "21 min old")
	if r.cell("sample") != "" {
		t.Fatal("a stale reading reached the cells")
	}
	r.now += 1800
	r.ok("cron")
	r.answer(200, "", reading(r.now-100, 22))
	r.ok("cron")
	r.now += 1800
	r.fails("cron", "stale", "") // a new episode
}

func TestReaderJSTriesRefusedSecretsOnce(t *testing.T) {
	r := newReaderJS(t)
	r.answer(401, "", "{}")
	r.fails("cron", "auth_failed", "HTTP 401")
	r.fails("cron", "auth_failed", "earlier")
	r.fails("tool:status", "auth_failed", "earlier")
	if len(r.requests) != 1 {
		t.Fatalf("%d requests with refused secrets", len(r.requests))
	}
	if mark := r.kept("refused"); len(mark) != 4 {
		t.Fatalf("mark %q", mark)
	}
	r.secrets["API_TOKEN"] = "token-2"
	r.answer(200, "", reading(readerNow-60, 22))
	r.ok("cron")
}

func TestReaderJSStatus(t *testing.T) {
	r := newReaderJS(t)
	r.answer(500, "", "oops")
	r.fails("tool:status", pdk.KindException, "HTTP 500")
	for _, v := range []string{"null", "7"} { // defined and never reported, or no reading
		if err := r.cells.Report(t.Context(), "reader-js.sample", json.RawMessage(v), ""); err != nil {
			t.Fatal(err)
		}
		r.fails("tool:status", pdk.KindException, "HTTP 500")
	}
	r.answer(429, "", "{}")
	r.fails("tool:status", pdk.KindException, "no reading yet")

	r.now += 60
	r.answer(200, "", reading(r.now-180, 21.5))
	if got := r.ok("tool:status"); !strings.Contains(got, `"age_s":180`) || !strings.Contains(got, `"fresh":true`) {
		t.Fatalf("status %s", got)
	}
	r.answer(500, "", "oops")
	r.now += 600
	if got := r.ok("tool:status"); !strings.Contains(got, `"age_s":780`) || !strings.Contains(got, `"fresh":false`) || !strings.Contains(got, `"value":21.5`) {
		t.Fatalf("status %s", got)
	}
}

func TestReaderJSNamesWhatIsWrongWithAnAnswer(t *testing.T) {
	r := newReaderJS(t)
	for body, want := range map[string]string{
		`{"ts":1}`:              "lacks value (number)",
		`{"ts":"1","value":1}`:  "lacks ts (integer)",
		`{"ts":1,"value":null}`: "lacks value (number)",
		`null`:                  "lacks ts (integer)",
		`<html>`:                "not JSON",
	} {
		r.answer(200, "", body)
		r.fails("cron", pdk.KindException, want)
	}
}

func TestReaderJSMakesNoRequestItShouldNot(t *testing.T) {
	r := newReaderJS(t)
	r.ok("health")
	for _, trigger := range []string{"init", "tool:other"} {
		if out := r.run(trigger); out.OK || out.Error != pdk.ErrUnknownTrigger {
			t.Errorf("%s: %+v", trigger, out)
		}
	}
	r.secrets["API_TOKEN"] = ""
	r.fails("health", pdk.KindException, "API_TOKEN is not set")
	r.fails("cron", "auth_failed", "API_TOKEN is not set")

	bad := readerJSWith(t, map[string]string{"station": "../x"})
	bad.fails("health", pdk.KindException, "config.station")
	bad.fails("cron", pdk.KindException, "config.station")
	if len(r.requests)+len(bad.requests) != 0 {
		t.Fatal("a request was made")
	}
}
