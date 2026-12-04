package telegram

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/igorrius/ganglion/telemetry/telemetrytest"
	"github.com/igorrius/ganglion/transport"
	"github.com/igorrius/ganglion/transport/telegram/telegramtest"
)

// noSecret fails when an error text holds the bot token or the file route.
func noSecret(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	for _, bad := range []string{testToken, "AAH-secret", "/file/bot"} {
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error %q holds %q", err, bad)
		}
	}
}

func TestFetchFileRoundTrip(t *testing.T) {
	rec := telemetrytest.Install(t)
	fake := telegramtest.NewServer(t, testToken)
	fake.AddFile("doc1", []byte("a,b\n1,2\n"))
	var got bytes.Buffer
	if err := newTransport(t, fake).FetchFile(context.Background(), "doc1", &got, 100); err != nil {
		t.Fatal(err)
	}
	if got.String() != "a,b\n1,2\n" {
		t.Fatalf("got %q", got.String())
	}
	if v := rec.Value(t, "ganglion.files.fetched", map[string]string{"result": "ok"}); v != 1 {
		t.Fatalf("fetched ok = %v", v)
	}
	if v := rec.Value(t, "ganglion.files.fetched.bytes", nil); v != 8 {
		t.Fatalf("bytes fetched = %v", v)
	}
}

func TestFetchFileExactlyMaxIsFine(t *testing.T) {
	fake := telegramtest.NewServer(t, testToken)
	fake.AddFile("doc1", []byte("12345"))
	var got bytes.Buffer
	if err := newTransport(t, fake).FetchFile(context.Background(), "doc1", &got, 5); err != nil || got.Len() != 5 {
		t.Fatalf("got %d bytes, err %v", got.Len(), err)
	}
}

func TestFetchFileCutAtMax(t *testing.T) {
	rec := telemetrytest.Install(t)
	fake := telegramtest.NewServer(t, testToken)
	// Telegram says 3 bytes and sends 10: the cut is by what arrives.
	fake.AddFileReporting("liar", []byte("0123456789"), 3)
	var got bytes.Buffer
	err := newTransport(t, fake).FetchFile(context.Background(), "liar", &got, 4)
	if !errors.Is(err, transport.ErrFileTooBig) {
		t.Fatalf("err = %v, want ErrFileTooBig", err)
	}
	if got.Len() > 4 {
		t.Fatalf("wrote %d bytes, max 4", got.Len())
	}
	noSecret(t, err)
	if v := rec.Value(t, "ganglion.files.fetched", map[string]string{"result": "too_big"}); v != 1 {
		t.Fatalf("fetched too_big = %v", v)
	}
}

func TestFetchFileReportedSizeOverMaxIsNotDownloaded(t *testing.T) {
	fake := telegramtest.NewServer(t, testToken)
	fake.AddFile("big", []byte("0123456789"))
	var got bytes.Buffer
	err := newTransport(t, fake).FetchFile(context.Background(), "big", &got, 9)
	if !errors.Is(err, transport.ErrFileTooBig) {
		t.Fatalf("err = %v, want ErrFileTooBig", err)
	}
	if got.Len() != 0 || fake.Calls("file") != 0 {
		t.Fatalf("downloaded: %d bytes, %d file requests", got.Len(), fake.Calls("file"))
	}
}

func TestFetchFileUnknownIDIsGone(t *testing.T) {
	rec := telemetrytest.Install(t)
	fake := telegramtest.NewServer(t, testToken)
	err := newTransport(t, fake).FetchFile(context.Background(), "nope", &bytes.Buffer{}, 100)
	if !errors.Is(err, transport.ErrFileGone) {
		t.Fatalf("err = %v, want ErrFileGone", err)
	}
	noSecret(t, err)
	if v := rec.Value(t, "ganglion.files.fetched", map[string]string{"result": "gone"}); v != 1 {
		t.Fatalf("fetched gone = %v", v)
	}
	if err := newTransport(t, fake).FetchFile(context.Background(), "", &bytes.Buffer{}, 100); !errors.Is(err, transport.ErrFileGone) {
		t.Fatalf("empty ref: %v", err)
	}
}

func TestFileErrorMapsTheBotAPIAnswers(t *testing.T) {
	cases := []struct {
		desc string
		want error
	}{
		{"Bad Request: file is too big", transport.ErrFileTooBig},
		{"Bad Request: wrong file_id or the file is temporarily unavailable", transport.ErrFileGone},
		{"Bad Request: invalid file_id", transport.ErrFileGone},
		{"Bad Request: file not found", transport.ErrFileGone},
	}
	for _, c := range cases {
		err := fileError(&apiError{Method: "getFile", Code: 400, Description: c.desc})
		if !errors.Is(err, c.want) {
			t.Errorf("%q gave %v, want %v", c.desc, err, c.want)
		}
	}
	other := &apiError{Method: "getFile", Code: 400, Description: "Bad Request: something else"}
	if err := fileError(other); errors.Is(err, transport.ErrFileGone) || errors.Is(err, transport.ErrFileTooBig) {
		t.Errorf("other 400 mapped: %v", err)
	}
	if err := fileError(&apiError{Method: "getFile", Code: 500, Description: "file_id"}); errors.Is(err, transport.ErrFileGone) {
		t.Errorf("a 500 mapped: %v", err)
	}
}

func TestFileURLRefusesUnsafePaths(t *testing.T) {
	c := newClient("http://example.com", testToken, nil)
	for _, p := range []string{"", "/etc/passwd", "../x", "a/../b", "http://evil/x", "a?b", "a#b", `a\b`} {
		if u, err := c.fileURL(p); err == nil {
			t.Errorf("path %q gave %q", p, u)
		}
	}
	u, err := c.fileURL("documents/file 1.txt")
	if err != nil || u != "http://example.com/file/bot"+testToken+"/documents/file%201.txt" {
		t.Fatalf("url %q, err %v", u, err)
	}
}

// A download that fails in the transport must not leak the URL it asked
// for, which holds the token.
func TestFetchFileTransportErrorHoldsNoSecret(t *testing.T) {
	rec := telemetrytest.Install(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/file/") {
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			_ = conn.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"file_path":"files/x","file_size":3}}`))
	}))
	t.Cleanup(srv.Close)
	tr, err := New(testToken, WithBaseURL(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	err = tr.FetchFile(context.Background(), "x", &bytes.Buffer{}, 100)
	if err == nil {
		t.Fatal("a dropped connection was not an error")
	}
	if errors.Is(err, transport.ErrFileGone) || errors.Is(err, transport.ErrFileTooBig) {
		t.Fatalf("err = %v", err)
	}
	noSecret(t, err)
	if strings.Contains(err.Error(), srv.URL) || strings.Contains(err.Error(), "files/x") {
		t.Fatalf("error %q holds the URL", err)
	}
	if v := rec.Value(t, "ganglion.files.fetched", map[string]string{"result": "error"}); v != 1 {
		t.Fatalf("fetched error = %v", v)
	}
}

func TestFetchFileHTTPErrorStatuses(t *testing.T) {
	status := http.StatusNotFound
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/file/") {
			w.WriteHeader(status)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"file_path":"files/x"}}`))
	}))
	t.Cleanup(srv.Close)
	tr, err := New(testToken, WithBaseURL(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.FetchFile(context.Background(), "x", &bytes.Buffer{}, 10); !errors.Is(err, transport.ErrFileGone) {
		t.Fatalf("404 gave %v", err)
	}
	status = http.StatusBadGateway
	err = tr.FetchFile(context.Background(), "x", &bytes.Buffer{}, 10)
	if err == nil || errors.Is(err, transport.ErrFileGone) {
		t.Fatalf("502 gave %v", err)
	}
	noSecret(t, err)
}

func TestFilesSetsTheRef(t *testing.T) {
	m := &message{
		Photo:    []fileInfo{{FileID: "small", FileSize: 1}, {FileID: "big", FileSize: 2}},
		Document: &fileInfo{FileID: "d"}, Voice: &fileInfo{FileID: "v"}, Sticker: &fileInfo{FileID: "s"},
	}
	var refs []string
	for _, f := range files(m) {
		refs = append(refs, string(f.Kind)+":"+f.Ref)
	}
	want := "photo:big document:d voice:v sticker:s"
	if got := strings.Join(refs, " "); got != want {
		t.Fatalf("refs %q, want %q", got, want)
	}
}
