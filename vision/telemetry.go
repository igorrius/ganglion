package vision

import (
	"context"
	"time"

	"github.com/igorrius/ganglion/internal/buckets"
	"github.com/igorrius/ganglion/provider"
	"github.com/igorrius/ganglion/router"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// instruments are the vision calls' metrics (R-OBS-8).
type instruments struct {
	looks metric.Int64Counter
	cost  metric.Float64Counter
	dur   metric.Float64Histogram
}

func newInstruments() instruments {
	m := otel.Meter("ganglion/vision")
	looks, _ := m.Int64Counter("ganglion.vision.looks",
		metric.WithDescription("Pictures the agent looked at with file.look, by outcome (answered, no_model, unavailable)."))
	cost, _ := m.Float64Counter("ganglion.vision.cost_usd",
		metric.WithDescription("What looking at pictures cost at catalogue prices, by model."))
	dur, _ := m.Float64Histogram("ganglion.vision.duration", metric.WithUnit("s"), buckets.Seconds,
		metric.WithDescription("How long a look took, all candidates tried included, by outcome."))
	return instruments{looks: looks, cost: cost, dur: dur}
}

// observe counts a look, its time and, when a model answered, its cost;
// the log line carries the model and the tokens, never the question or the
// answer.
func (k *Looker) observe(ctx context.Context, outcome string, c router.Candidate, u provider.Usage, start time.Time) {
	out := metric.WithAttributes(attribute.String("outcome", outcome))
	k.in.looks.Add(ctx, 1, out)
	took := k.now().Sub(start)
	k.in.dur.Record(ctx, took.Seconds(), out)
	if outcome != outcomeAnswered {
		k.log.Warn("vision: no answer", "outcome", outcome, "ms", took.Milliseconds())
		return
	}
	cost := c.Cost(u.InputTokens, u.OutputTokens)
	k.in.cost.Add(ctx, cost, metric.WithAttributes(attribute.String("model", c.Model)))
	k.log.Info("vision: looked", "provider", c.Provider, "model", c.Model, "input_tokens", u.InputTokens,
		"output_tokens", u.OutputTokens, "cost_usd", cost, "ms", took.Milliseconds())
}
