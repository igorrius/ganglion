package pdf

import (
	"context"
	"errors"
	"time"

	"github.com/igorrius/ganglion/internal/buckets"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// outcome is how a run ended, a closed set for a metric label.
type outcome string

const (
	outcomeOK        outcome = "ok"
	outcomeEncrypted outcome = "encrypted"
	outcomeNoProgram outcome = "no_program"
	outcomeNoSandbox outcome = "no_sandbox"
	outcomeNoPage    outcome = "no_page"
	outcomeTimeout   outcome = "timeout"
	outcomeTooLarge  outcome = "too_large"
	outcomeFailed    outcome = "failed"
	outcomeNotLent   outcome = "not_lent"
	outcomeCancelled outcome = "cancelled"
)

// outcomes maps this package's errors to their outcome.
var outcomes = map[error]outcome{
	ErrEncrypted: outcomeEncrypted, ErrNoProgram: outcomeNoProgram, ErrNoSandbox: outcomeNoSandbox,
	ErrNoPage: outcomeNoPage, ErrTimeout: outcomeTimeout, ErrTooLarge: outcomeTooLarge, ErrFailed: outcomeFailed,
}

func outcomeOf(err error) outcome {
	if err == nil {
		return outcomeOK
	}
	if o, ok := outcomes[err]; ok {
		return o
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return outcomeCancelled
	}
	return outcomeNotLent
}

// instruments are the runs' metrics (R-OBS-8).
type instruments struct {
	runs metric.Int64Counter
	dur  metric.Float64Histogram
}

func newInstruments() instruments {
	m := otel.Meter("ganglion/pdf")
	runs, _ := m.Int64Counter("ganglion.pdf.runs",
		metric.WithDescription("Runs of pdftotext and pdftoppm on a sent PDF, by program and outcome."))
	dur, _ := m.Float64Histogram("ganglion.pdf.duration", metric.WithUnit("s"), buckets.Seconds,
		metric.WithDescription("How long a run on a sent PDF took, lending included, by program."))
	return instruments{runs: runs, dur: dur}
}

func (r *Reader) observe(ctx context.Context, program string, how outcome, took time.Duration) {
	r.in.runs.Add(ctx, 1, metric.WithAttributes(attribute.String("program", program), attribute.String("outcome", string(how))))
	r.in.dur.Record(ctx, took.Seconds(), metric.WithAttributes(attribute.String("program", program)))
}
