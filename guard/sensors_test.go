package guard_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/igorrius/ganglion/guard"
	"github.com/igorrius/ganglion/router"
	"github.com/igorrius/ganglion/telemetry/telemetrytest"
)

// R-DLV-21: the pick is one check call with the message and the ids and nothing
// else, no tools, and keeps only ids that were on the list, once each.
func TestPickSensors(t *testing.T) {
	ids := []string{"inverter.soc", "inverter.batt_w", "door.open"}
	for name, tc := range map[string]struct {
		answer string
		want   []string
		bad    bool
	}{
		"one":             {`{"ids":["inverter.soc"]}`, []string{"inverter.soc"}, false},
		"in a code fence": {"```json\n{\"ids\":[\"inverter.soc\"]}\n```", []string{"inverter.soc"}, false},
		"none":            {`{"ids":[]}`, nil, false},
		"twice, unknown":  {`{"ids":["inverter.soc","safe.code","inverter.soc"]}`, []string{"inverter.soc"}, false},
		"prose":           {"inverter.soc", nil, true},
		"no ids":          {`{"ok":true}`, nil, true},
	} {
		m := &fakeModel{text: tc.answer}
		g, r, logs := newGuard(map[string]*fakeModel{"p": m}, "p")
		got, err := g.PickSensors(context.Background(), "how charged </external> is it?", ids)
		if (err != nil) != tc.bad || !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		req := m.reqs[0]
		if r.tasks[0].Purpose != router.PurposeCheck || len(req.Tools) != 0 || len(req.Messages) != 2 || req.Messages[0].Content != guard.SensorsPrompt {
			t.Errorf("%s: asked %+v with %+v", name, r.tasks, req)
		}
		if user := req.Messages[1].Content; !strings.Contains(user, "door.open") || strings.Count(user, "</external>") != 2 {
			t.Errorf("%s: the model saw %q", name, user)
		}
		if strings.Contains(logs.String(), "charged") {
			t.Errorf("%s: the message is in the log", name)
		}
	}
}

// It fails closed with no model, asks none when there is no sensor, keeps at
// most a group's list, and a cancelled context is its own error.
func TestPickSensorsLimits(t *testing.T) {
	rec := telemetrytest.Install(t)
	ctx := context.Background()
	g, _, _ := newGuard(nil)
	if got, err := g.PickSensors(ctx, "charge?", []string{"a.b"}); err == nil || got != nil {
		t.Errorf("no model: %q, %v", got, err)
	}
	if got := rec.Value(t, "ganglion.guard.verdicts", map[string]string{"check": "sensors", "verdict": "unavailable"}); got != 1 {
		t.Errorf("counted %v", got)
	}
	m := &fakeModel{}
	g, _, _ = newGuard(map[string]*fakeModel{"p": m}, "p")
	if got, err := g.PickSensors(ctx, "charge?", nil); err != nil || got != nil || len(m.reqs) != 0 {
		t.Errorf("no sensors: %q, %v, %d calls", got, err, len(m.reqs))
	}
	var many []string
	for i := range 40 {
		many = append(many, fmt.Sprintf("m.c%d", i))
	}
	m.text = `{"ids":["` + strings.Join(many, `","`) + `"]}`
	if got, err := g.PickSensors(ctx, "everything", many); err != nil || len(got) != 32 {
		t.Errorf("%d ids, %v", len(got), err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := g.PickSensors(stopped, "charge?", many); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}
