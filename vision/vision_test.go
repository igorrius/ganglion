package vision_test

import (
	"context"
	"errors"
	"testing"

	"github.com/igorrius/ganglion/provider"
	"github.com/igorrius/ganglion/router"
	"github.com/igorrius/ganglion/telemetry/telemetrytest"
	"github.com/igorrius/ganglion/vision"
)

type fakeRouter struct {
	cands   []router.Candidate
	err     error
	tasks   []router.TaskReq
	reports []error
}

func (r *fakeRouter) Route(_ context.Context, t router.TaskReq) ([]router.Candidate, error) {
	r.tasks = append(r.tasks, t)
	return r.cands, r.err
}

func (r *fakeRouter) Report(_ router.Candidate, err error) { r.reports = append(r.reports, err) }

type fakeModel struct {
	text string
	err  error
	reqs []provider.ChatRequest
}

func (m *fakeModel) Name() string { return "fake" }

func (m *fakeModel) Chat(_ context.Context, req provider.ChatRequest) (provider.ChatResponse, error) {
	m.reqs = append(m.reqs, req)
	if m.err != nil {
		return provider.ChatResponse{}, m.err
	}
	return provider.ChatResponse{Message: provider.Message{Role: provider.RoleAssistant, Content: m.text},
		Usage: provider.Usage{InputTokens: 1_000_000, OutputTokens: 0}}, nil
}

var img = provider.Image{MIME: "image/png", Data: []byte{1, 2, 3}}

// One call with no tools and no history: the fixed prompt, then the
// question with the picture; a failed model is passed over.
func TestLookAsksTheVisionModelsInOrder(t *testing.T) {
	rec := telemetrytest.Install(t)
	down := &fakeModel{err: &provider.Error{Provider: "a", Kind: provider.KindRateLimit}}
	up := &fakeModel{text: " A meter showing 1234 kWh. "}
	r := &fakeRouter{cands: []router.Candidate{{Provider: "a", Model: "va"}, {Provider: "b", Model: "vb", PriceInMTok: 0.5}}}
	k := vision.New(r, map[string]provider.Provider{"a": down, "b": up})
	got, err := k.Look(context.Background(), vision.Request{Image: img, Question: "what does the meter show?"})
	if err != nil || got != "A meter showing 1234 kWh." {
		t.Fatalf("%q, %v", got, err)
	}
	if task := r.tasks[0]; task != (router.TaskReq{Purpose: router.PurposeVision, Turn: true, Vision: true}) {
		t.Fatalf("task = %+v", task)
	}
	req := up.reqs[0]
	if len(req.Tools) != 0 || len(req.Messages) != 2 || req.Messages[0].Content != vision.Prompt ||
		req.Messages[1].Content != "what does the meter show?" || len(req.Messages[1].Images) != 1 {
		t.Fatalf("request = %+v", req)
	}
	if len(r.reports) != 2 || r.reports[1] != nil {
		t.Fatalf("reports = %v", r.reports)
	}
	if got := rec.Value(t, "ganglion.vision.looks", map[string]string{"outcome": "answered"}); got != 1 {
		t.Fatalf("looks = %v", got)
	}
	if got := rec.Value(t, "ganglion.vision.cost_usd", map[string]string{"model": "vb"}); got != 0.5 {
		t.Fatalf("cost = %v", got)
	}
}

// A local-only session asks for local models only (R-RTR-4).
func TestLookKeepsTheSessionsPrivacy(t *testing.T) {
	r := &fakeRouter{err: router.ErrNoCandidate}
	_, err := vision.New(r, nil).Look(context.Background(), vision.Request{Image: img, Question: "q", LocalOnly: true})
	if !errors.Is(err, vision.ErrNoModel) || r.tasks[0].Privacy != "local-only" {
		t.Fatalf("err = %v, task = %+v", err, r.tasks)
	}
}

func TestLookWithNoAnswerIsUnavailable(t *testing.T) {
	rec := telemetrytest.Install(t)
	r := &fakeRouter{cands: []router.Candidate{{Provider: "a", Model: "va"}, {Provider: "gone", Model: "x"}}}
	empty := &fakeModel{text: "  "}
	_, err := vision.New(r, map[string]provider.Provider{"a": empty}).Look(context.Background(), vision.Request{Image: img, Question: "q"})
	if !errors.Is(err, vision.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if got := rec.Value(t, "ganglion.vision.looks", map[string]string{"outcome": "unavailable"}); got != 1 {
		t.Fatalf("looks = %v", got)
	}
}
