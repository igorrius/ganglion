package telegram

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/igorrius/ganglion/transport"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// methodFile is the method label of a file download in the traces and the
// API duration metric.
const methodFile = "file"

// Results of a fetch, as the metric labels them.
const (
	fetchOK     = "ok"
	fetchTooBig = "too_big"
	fetchGone   = "gone"
	fetchError  = "error"
)

// fetchedCounter counts the fetches of files, by result, and the bytes
// they brought (R-OBS-8).
type fetchedCounter struct {
	n     metric.Int64Counter
	bytes metric.Int64Counter
}

func newFetchedCounter() fetchedCounter {
	m := otel.Meter("ganglion/telegram")
	n, _ := m.Int64Counter("ganglion.files.fetched",
		metric.WithDescription("Files fetched from Telegram on demand, by result: ok, too_big, gone or error"))
	b, _ := m.Int64Counter("ganglion.files.fetched.bytes", metric.WithUnit("By"),
		metric.WithDescription("Bytes of files fetched from Telegram"))
	return fetchedCounter{n, b}
}

func (f fetchedCounter) add(ctx context.Context, result string, bytes int64) {
	f.n.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	if bytes > 0 {
		f.bytes.Add(ctx, bytes)
	}
}

// FetchFile writes the file the channel knows as ref (a file_id taken from
// event.File.Ref) to w, at most limit bytes. A file that is larger, by what
// Telegram reports or by what it sends, gives transport.ErrFileTooBig,
// and one the channel does not have gives transport.ErrFileGone; w may
// then hold the first limit bytes. No error holds the bot token or the file's
// URL.
func (t *Transport) FetchFile(ctx context.Context, ref string, w io.Writer, limit int64) error {
	n, err := t.c.fetchFile(ctx, ref, w, limit)
	result := fetchOK
	switch {
	case errors.Is(err, transport.ErrFileTooBig):
		result = fetchTooBig
	case errors.Is(err, transport.ErrFileGone):
		result = fetchGone
	case err != nil:
		result = fetchError
	}
	t.fetched.add(ctx, result, n)
	return err
}

// fileMeta is the Bot API File: where the bytes are, and how many.
type fileMeta struct {
	FileSize int64  `json:"file_size"` // 0 when Telegram does not say
	FilePath string `json:"file_path"`
}

// fetchFile asks where the file is and downloads it, returning the bytes
// written to w.
func (c *client) fetchFile(ctx context.Context, ref string, w io.Writer, limit int64) (int64, error) {
	if ref == "" {
		return 0, fmt.Errorf("telegram: fetch file: empty reference: %w", transport.ErrFileGone)
	}
	var meta fileMeta
	if err := c.call(ctx, "getFile", struct {
		FileID string `json:"file_id"`
	}{ref}, &meta); err != nil {
		return 0, fileError(err)
	}
	if meta.FileSize > limit {
		return 0, fmt.Errorf("telegram: fetch file: reported %d bytes, limit %d: %w", meta.FileSize, limit, transport.ErrFileTooBig)
	}
	u, err := c.fileURL(meta.FilePath)
	if err != nil {
		return 0, err
	}
	return c.download(ctx, u, w, limit)
}

// fileError maps the Bot API's answers about a file to the transport's
// errors; any other error is returned as it is (already redacted).
func fileError(err error) error {
	var ae *apiError
	if !errors.As(err, &ae) || ae.Code != http.StatusBadRequest {
		return err
	}
	d := strings.ToLower(ae.Description)
	switch {
	case strings.Contains(d, "file is too big"):
		return fmt.Errorf("telegram: fetch file: %w", transport.ErrFileTooBig)
	case strings.Contains(d, "file_id") || strings.Contains(d, "file not found"):
		return fmt.Errorf("telegram: fetch file: %w", transport.ErrFileGone)
	}
	return err
}

// fileURL is where the bytes of the file at path are. The path is the
// server's text: it must stay a relative path under the file route.
func (c *client) fileURL(path string) (string, error) {
	if path == "" || strings.HasPrefix(path, "/") || strings.Contains(path, "..") ||
		strings.ContainsAny(path, ":?#\\") {
		return "", fmt.Errorf("telegram: fetch file: unusable file path: %w", transport.ErrFileGone)
	}
	segs := strings.Split(path, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return c.base + "/file/bot" + c.token + "/" + strings.Join(segs, "/"), nil
}

// download GETs u, traced and timed like an API call, and copies at most
// limit bytes of the body to w.
func (c *client) download(ctx context.Context, u string, w io.Writer, limit int64) (n int64, err error) {
	ctx, span := c.tracer.Start(ctx, "telegram "+methodFile, trace.WithSpanKind(trace.SpanKindClient))
	started, code := time.Now(), "error"
	defer func() {
		c.dur.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attribute.String("method", methodFile), attribute.String("code", code)))
		span.SetAttributes(attribute.String("http.status_code", code))
		if err != nil {
			span.SetStatus(codes.Error, code)
		}
		span.End()
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, c.failDownload(err)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, c.failDownload(err)
	}
	defer func() { _ = resp.Body.Close() }()
	code = strconv.Itoa(resp.StatusCode)
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return 0, fmt.Errorf("telegram: fetch file: %w", transport.ErrFileGone)
	case resp.StatusCode != http.StatusOK:
		return 0, fmt.Errorf("telegram: %s: %d %s", methodFile, resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	n, err = io.Copy(w, io.LimitReader(resp.Body, limit))
	if err != nil {
		return n, c.failDownload(err)
	}
	var probe [1]byte
	if m, _ := io.ReadFull(resp.Body, probe[:]); m > 0 {
		return n, fmt.Errorf("telegram: fetch file: more than %d bytes: %w", limit, transport.ErrFileTooBig)
	}
	return n, nil
}

// failDownload is fail for the download: the *url.Error around a transport
// failure holds the whole URL, so only what it wraps is kept.
func (c *client) failDownload(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		err = fmt.Errorf("%w", ue.Err)
	}
	return c.fail(methodFile, err)
}
