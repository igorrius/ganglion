package agent

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/igorrius/ganglion/event"
	"github.com/igorrius/ganglion/telemetry/telemetrytest"
)

// albumItem is one message of an album sent by the owner.
func albumItem(album, text string, f event.File) event.Event {
	return outsideMessage(event.Message{From: owner, Name: "Igor", Text: text, Album: album, Files: []event.File{f}})
}

// albumEnv is an env whose album wait is counted, not slept.
func albumEnv(t *testing.T) (*addEnv, *[]time.Duration) {
	t.Helper()
	e := newEnv(t, Config{}, registry(t))
	var waits []time.Duration
	e.deps.After = func(d time.Duration) <-chan time.Time {
		waits = append(waits, d)
		c := make(chan time.Time, 1)
		c <- time.Time{}
		return c
	}
	return onQueue(t, e, Config{}), &waits
}

var albumPhoto = event.File{Kind: event.FilePhoto, Type: "image/jpeg", Size: 2048}

// R-LIVE-1: an album is one turn: one model call, every file noted, the
// other messages taken.
func TestAlbumIsOneTurn(t *testing.T) {
	e, waits := albumEnv(t)
	a, b, c := albumItem("g1", "the trip", albumPhoto), albumItem("g1", "", albumPhoto), albumItem("g1", "", invoice)
	e.put(t, a, b, c)
	e.smart.push(say("seen"))
	_, st := e.next(t)
	if !slices.Equal(st.Taken, []string{b.ID, c.ID}) {
		t.Fatalf("Taken %v", st.Taken)
	}
	reqs := e.smart.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d model calls, want 1", len(reqs))
	}
	last := lastUserRaw(reqs[0])
	if n := strings.Count(last, "[file came:"); n != 3 || !strings.Contains(last, "the trip") {
		t.Fatalf("user message %q: %d file notes", last, n)
	}
	if len(*waits) != 1 || (*waits)[0] != albumWindow {
		t.Fatalf("waits %v, want one of %v", *waits, albumWindow)
	}
}

// A sibling of another album or from another sender ends the run. The
// ordinary additions may still take a message of the same person, so the
// album counter shows what the album stage took.
func TestAlbumRunStopsAtAnotherAlbum(t *testing.T) {
	rec := telemetrytest.Install(t)
	e, _ := albumEnv(t)
	e.put(t, albumItem("g1", "", albumPhoto), albumItem("g2", "", albumPhoto), albumItem("g1", "", albumPhoto))
	e.smart.push(say("seen"))
	e.next(t)
	if got := rec.Value(t, "ganglion.agent.album_joined", nil); got != 0 {
		t.Fatalf("album joined %v, want 0", got)
	}
}

func TestAlbumRunStopsAtAnotherSender(t *testing.T) {
	e, _ := albumEnv(t)
	b := albumItem("g1", "", albumPhoto)
	stranger := outsideMessage(event.Message{From: "telegram:user:99", Album: "g1", Files: []event.File{albumPhoto}})
	late := albumItem("g1", "", albumPhoto)
	e.put(t, albumItem("g1", "", albumPhoto), b, stranger, late)
	e.smart.push(say("seen"))
	_, st := e.next(t)
	if !slices.Equal(st.Taken, []string{b.ID}) {
		t.Fatalf("Taken %v, want only %s", st.Taken, b.ID)
	}
}

// A forward among the siblings keeps the taint.
func TestAlbumKeepsTheOutsideMark(t *testing.T) {
	e, _ := albumEnv(t)
	a := albumItem("g1", "", albumPhoto)
	b := outsideMessage(event.Message{From: owner, Name: "Igor", Album: "g1", Forwarded: true, Files: []event.File{albumPhoto}})
	e.put(t, a, b)
	e.smart.push(say("seen"))
	e.next(t)
	if !e.state(t).Tainted {
		t.Fatal("session not tainted by a forwarded album item")
	}
}

// A lone message waits for nothing.
func TestLoneMessageDoesNotWaitForAnAlbum(t *testing.T) {
	e, waits := albumEnv(t)
	e.put(t, from("hello"))
	e.smart.push(say("hi"))
	e.next(t)
	if len(*waits) != 0 {
		t.Fatalf("waited %v", *waits)
	}
}

// A message older than the window finds its siblings in the inbox already.
func TestAlbumDoesNotWaitWhenItsWindowIsOver(t *testing.T) {
	e, waits := albumEnv(t)
	a, b := albumItem("g1", "", albumPhoto), albumItem("g1", "", albumPhoto)
	e.put(t, a, b)
	e.now = t0.Add(albumWindow + time.Second)
	e.smart.push(say("seen"))
	_, st := e.next(t)
	if len(*waits) != 0 {
		t.Fatalf("waited %v", *waits)
	}
	if !slices.Equal(st.Taken, []string{b.ID}) {
		t.Fatalf("Taken %v", st.Taken)
	}
}
