package files_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/sqlitedb"
	"github.com/igorrius/ganglion/telemetry/telemetrytest"
)

// remote is a fake channel: bytes by reference, and a count of fetches.
type remote struct {
	mu    sync.Mutex
	data  map[string][]byte
	calls int
	err   error
}

func (r *remote) fetch(_ context.Context, channel, ref string, w io.Writer, _ int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.err != nil {
		return r.err
	}
	_, err := w.Write(r.data[channel+":"+ref])
	return err
}

type kit struct {
	store *files.Store
	dir   string
	now   *time.Time
	rem   *remote
}

func newKit(t *testing.T, lim files.Limits, opts ...files.Option) *kit {
	t.Helper()
	ctx := context.Background()
	db, err := sqlitedb.Open(ctx, filepath.Join(t.TempDir(), "files.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	k := &kit{dir: filepath.Join(t.TempDir(), "files"), now: new(time.Time), rem: &remote{data: map[string][]byte{}}}
	*k.now = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	opts = append([]files.Option{files.WithClock(func() time.Time { return *k.now })}, opts...)
	if k.store, err = files.New(ctx, db, k.dir, lim, k.rem.fetch, opts...); err != nil {
		t.Fatal(err)
	}
	return k
}

func item(ref string, size int64) files.Item {
	return files.Item{Conv: "telegram:user:1", MsgRef: "m1", Sender: "telegram:user:1", Channel: "telegram", ChannelRef: ref,
		Kind: "document", Name: "a.txt", MIME: "text/plain", Size: size}
}

func read(t *testing.T, o files.Opened) string {
	t.Helper()
	defer func() { _ = o.Body.Close() }()
	b, err := io.ReadAll(o.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var roomy = files.Limits{Keep: time.Hour, MaxSize: 1 << 20, MaxTotal: 1 << 30}

func TestRecordIsIdempotentAndGetReturnsTheRow(t *testing.T) {
	k, ctx := newKit(t, roomy), context.Background()
	id, err := k.store.Record(ctx, item("F1", 5))
	if err != nil || !strings.HasPrefix(id, "f") || len(id) != 8 {
		t.Fatalf("id %q, %v", id, err)
	}
	if again, err := k.store.Record(ctx, item("F1", 5)); err != nil || again != id {
		t.Fatalf("second record = %q, %v; want %q", again, err, id)
	}
	if other, _ := k.store.Record(ctx, item("F2", 5)); other == id {
		t.Fatal("two files share an id")
	}
	f, err := k.store.Get(ctx, "telegram:user:1", id)
	if err != nil || f.Name != "a.txt" || f.Size != 5 || f.Digest != "" || !f.Fetched.IsZero() || !f.Created.Equal(*k.now) {
		t.Fatalf("file %+v, %v", f, err)
	}
}

func TestAnotherConversationSeesNothing(t *testing.T) {
	k, ctx := newKit(t, roomy), context.Background()
	id, _ := k.store.Record(ctx, item("F1", 5))
	_, errOther := k.store.Get(ctx, "telegram:user:2", id)
	_, errMissing := k.store.Get(ctx, "telegram:user:1", "fzzzzzzz")
	if !errors.Is(errOther, files.ErrNotFound) || errOther.Error() != errMissing.Error() {
		t.Fatalf("other chat: %v; missing id: %v", errOther, errMissing)
	}
	k.rem.data["telegram:F1"] = []byte("hello")
	if _, err := k.store.Open(ctx, "telegram:user:2", id); !errors.Is(err, files.ErrNotFound) || k.rem.calls != 0 {
		t.Fatalf("Open from another chat: %v, %d fetches", err, k.rem.calls)
	}
}

func TestOpenFetchesOnceAndKeepsTheBytesUnderTheirDigest(t *testing.T) {
	k, ctx := newKit(t, roomy), context.Background()
	id, _ := k.store.Record(ctx, item("F1", 5))
	k.rem.data["telegram:F1"] = []byte("hello")
	sum := sha256.Sum256([]byte("hello"))
	digest := hex.EncodeToString(sum[:])
	for range 2 {
		o, err := k.store.Open(ctx, "telegram:user:1", id)
		if err != nil || o.Size != 5 || o.File.Digest != digest || read(t, o) != "hello" {
			t.Fatalf("open %+v, %v", o, err)
		}
	}
	if k.rem.calls != 1 {
		t.Fatalf("%d fetches, want 1", k.rem.calls)
	}
	if _, err := os.Stat(filepath.Join(k.dir, digest)); err != nil {
		t.Fatal(err)
	}
	if f, _ := k.store.Get(ctx, "telegram:user:1", id); f.Digest != digest || !f.Fetched.Equal(*k.now) {
		t.Fatalf("row after fetch %+v", f)
	}
	if left, _ := filepath.Glob(filepath.Join(k.dir, ".fetch-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestACapCutsAServerThatSendsMoreThanItSaid(t *testing.T) {
	rec := telemetrytest.Install(t)
	k, ctx := newKit(t, files.Limits{MaxSize: 10, MaxTotal: 1 << 20}), context.Background()
	id, _ := k.store.Record(ctx, item("F1", 3)) // said 3, sends 20
	k.rem.data["telegram:F1"] = bytes.Repeat([]byte("x"), 20)
	if _, err := k.store.Open(ctx, "telegram:user:1", id); !errors.Is(err, files.ErrTooBig) {
		t.Fatalf("err %v, want ErrTooBig", err)
	}
	if left, _ := os.ReadDir(k.dir); len(left) != 0 {
		t.Fatalf("the cut file left %d entries", len(left))
	}
	if f, _ := k.store.Get(ctx, "telegram:user:1", id); f.Digest != "" {
		t.Fatal("a cut file got a digest")
	}
	if got := rec.Value(t, "ganglion.files.fetches", map[string]string{"outcome": "too_big"}); got != 1 {
		t.Fatalf("too_big fetches = %v", got)
	}
}

func TestAReportedSizeOverTheCapIsRefusedWithoutAFetch(t *testing.T) {
	k, ctx := newKit(t, files.Limits{MaxSize: 10, MaxTotal: 1 << 20}), context.Background()
	id, _ := k.store.Record(ctx, item("F1", 11))
	if _, err := k.store.Open(ctx, "telegram:user:1", id); !errors.Is(err, files.ErrTooBig) || k.rem.calls != 0 {
		t.Fatalf("err %v, %d fetches", err, k.rem.calls)
	}
}

func TestAFailedFetchIsUnavailableWithoutTheChannelsWords(t *testing.T) {
	k, ctx := newKit(t, roomy), context.Background()
	id, _ := k.store.Record(ctx, item("F1", 5))
	cause := errors.New("GET https://api.example.com/file/bot123:SECRET/x: 502")
	k.rem.err = cause
	_, err := k.store.Open(ctx, "telegram:user:1", id)
	if !errors.Is(err, files.ErrUnavailable) || !errors.Is(err, cause) {
		t.Fatalf("err %v: want ErrUnavailable with the cause behind it", err)
	}
	if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "502") {
		t.Fatalf("the channel's words are in %q", err)
	}
}

func TestTheTotalCapRemovesTheOldestBytesAndKeepsTheRows(t *testing.T) {
	rec := telemetrytest.Install(t)
	k, ctx := newKit(t, files.Limits{MaxSize: 100, MaxTotal: 10}), context.Background()
	conv := "telegram:user:1"
	open := func(ref, body string) string {
		k.rem.data["telegram:"+ref] = []byte(body)
		id, err := k.store.Record(ctx, item(ref, int64(len(body))))
		if err != nil {
			t.Fatal(err)
		}
		o, err := k.store.Open(ctx, conv, id)
		if err != nil {
			t.Fatal(err)
		}
		_ = o.Body.Close()
		*k.now = k.now.Add(time.Minute)
		return id
	}
	a := open("A", "aaaa")
	b := open("B", "bbbb")
	c := open("C", "cccc") // 4+4+4 > 10: the oldest, A, goes first
	fa, _ := k.store.Get(ctx, conv, a)
	if _, err := os.Stat(filepath.Join(k.dir, fa.Digest)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the oldest bytes stayed: %v", err)
	}
	for _, id := range []string{b, c} {
		f, _ := k.store.Get(ctx, conv, id)
		if _, err := os.Stat(filepath.Join(k.dir, f.Digest)); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if fa.Digest == "" {
		t.Fatal("the row of an evicted file lost its digest")
	}
	if got := rec.Value(t, "ganglion.files.evicted", nil); got != 1 {
		t.Fatalf("ganglion.files.evicted = %v, want 1", got)
	}
	if got := rec.Value(t, "ganglion.files.evicted.bytes", nil); got != 4 {
		t.Fatalf("ganglion.files.evicted.bytes = %v, want 4", got)
	}
}

func TestOpenFetchesAgainWhenTheBytesWereRemoved(t *testing.T) {
	k, ctx := newKit(t, roomy), context.Background()
	id, _ := k.store.Record(ctx, item("F1", 5))
	k.rem.data["telegram:F1"] = []byte("hello")
	o, err := k.store.Open(ctx, "telegram:user:1", id)
	if err != nil {
		t.Fatal(err)
	}
	_ = o.Body.Close()
	if err := os.Remove(filepath.Join(k.dir, o.File.Digest)); err != nil { // the janitor's work
		t.Fatal(err)
	}
	o, err = k.store.Open(ctx, "telegram:user:1", id)
	if err != nil || read(t, o) != "hello" || k.rem.calls != 2 {
		t.Fatalf("reopen: %v, %d fetches", err, k.rem.calls)
	}
}

func TestConcurrentOpensOfOneFileAgree(t *testing.T) {
	k, ctx := newKit(t, roomy), context.Background()
	id, _ := k.store.Record(ctx, item("F1", 5))
	k.rem.data["telegram:F1"] = []byte("hello")
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o, err := k.store.Open(ctx, "telegram:user:1", id)
			if err != nil {
				t.Error(err)
				return
			}
			if got := read(t, o); got != "hello" {
				t.Errorf("read %q", got)
			}
		}()
	}
	wg.Wait()
	if left, _ := filepath.Glob(filepath.Join(k.dir, ".fetch-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestRecordDropsRowsOlderThanNinetyDays(t *testing.T) {
	k, ctx := newKit(t, roomy), context.Background()
	old, _ := k.store.Record(ctx, item("F1", 5))
	*k.now = k.now.Add(91 * 24 * time.Hour)
	if _, err := k.store.Record(ctx, item("F2", 5)); err != nil {
		t.Fatal(err)
	}
	if _, err := k.store.Get(ctx, "telegram:user:1", old); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("the old row stayed: %v", err)
	}
}
