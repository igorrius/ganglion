package files

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// outcome is how a fetch ended, a closed set for a metric label.
type outcome string

const (
	outcomeOK          outcome = "ok"
	outcomeTooBig      outcome = "too_big"
	outcomeUnavailable outcome = "unavailable"
)

// telemetry is the store's metrics (R-OBS-8): how fetches ended and what
// the total cap evicted.
type telemetry struct {
	fetches      metric.Int64Counter
	evicted      metric.Int64Counter
	evictedBytes metric.Int64Counter
}

func newTelemetry() telemetry {
	m := otel.Meter("ganglion/files")
	var t telemetry
	t.fetches, _ = m.Int64Counter("ganglion.files.fetches",
		metric.WithDescription("Fetches of a received file's bytes, by outcome: ok, too_big, unavailable."))
	t.evicted, _ = m.Int64Counter("ganglion.files.evicted",
		metric.WithDescription("Files whose bytes were removed to keep the store under files.max_total."))
	t.evictedBytes, _ = m.Int64Counter("ganglion.files.evicted.bytes", metric.WithUnit("By"),
		metric.WithDescription("Bytes removed to keep the store under files.max_total."))
	return t
}

func (t telemetry) fetched(ctx context.Context, how outcome) {
	t.fetches.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", string(how))))
}

func (t telemetry) evict(ctx context.Context, files, bytes int64) {
	t.evicted.Add(ctx, files)
	t.evictedBytes.Add(ctx, bytes)
}
