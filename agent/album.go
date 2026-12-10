package agent

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/igorrius/ganglion/event"
)

const (
	// albumWindow is how long after its first message an album is awaited:
	// Telegram delivers an album's messages within moments, in separate
	// updates.
	albumWindow = 2 * time.Second
	// maxAlbum is how many messages an album has (Telegram's limit).
	maxAlbum = 10
)

// album joins the messages of an album into the turn of the first one
// (R-LIVE-1): the items arrive as separate messages, and answering each would
// cost a turn each. The turn waits for the rest of the album to reach the
// inbox, then takes the unbroken run of messages behind it that belong to the
// same album, as an addition does, so each is confirmed only once it is in
// the inbox (R-DLV-2). The text and the files of the items become one message.
func (a *Agent) album(ctx context.Context, t *turn) (bool, error) {
	if t.event.Kind != event.KindMessage || t.msg.Album == "" || t.grant != nil {
		return false, nil
	}
	if !a.awaitAlbum(ctx, t.event.At) {
		return false, ctx.Err()
	}
	behind, err := a.d.Inbox.Behind(ctx, t.event, maxAlbum)
	if err != nil {
		if ctx.Err() == nil {
			a.log.Warn("agent: inbox not read for an album", "conv", t.event.Conv, "err", err)
			a.in.inboxErrors.Add(ctx, 1)
		}
		return false, nil
	}
	n := 0
	for _, e := range behind {
		if len(t.taken)+1 >= maxAlbum {
			break
		}
		m, ok := a.addition(ctx, t, e)
		if !ok || m.Album != t.msg.Album {
			break
		}
		a.fold(ctx, t, e.ID, m)
		n++
	}
	if n > 0 {
		a.log.Info("agent: album joined", "conv", t.event.Conv, "count", n+1)
	}
	return false, nil
}

// awaitAlbum waits until the album's window, counted from at, has passed; it
// never waits longer than the window from now, and not at all when the window
// is over already (a node catching up finds the siblings in the inbox). It
// reports false when ctx ended first.
func (a *Agent) awaitAlbum(ctx context.Context, at time.Time) bool {
	d := min(at.Add(albumWindow).Sub(a.d.Now()), albumWindow)
	if d <= 0 {
		return true
	}
	select {
	case <-a.d.After(d):
		return true
	case <-ctx.Done():
		return false
	}
}

// fold adds an album's item to the turn's message: its files, its text on a
// line of its own, and any outside mark it carries, so taint is not lost. The
// reply answers the newest item.
func (a *Agent) fold(ctx context.Context, t *turn, id string, m event.Message) {
	t.msg.Files = append(slices.Clone(t.msg.Files), m.Files...)
	if s := strings.TrimSpace(m.Text); s != "" {
		t.msg.Text = strings.TrimSpace(t.msg.Text + "\n" + s)
	}
	t.msg.Forwarded = t.msg.Forwarded || m.Forwarded
	t.msg.ExternalReply = t.msg.ExternalReply || m.ExternalReply
	if t.msg.Quote == "" {
		t.msg.Quote = m.Quote
	}
	t.taken = append(t.taken, id)
	t.msg.Ref = m.Ref
	t.refs = append(t.refs, m.Ref)
	a.report(t, m.Ref, event.StageAdded)
	a.in.albumJoined.Add(ctx, 1)
}
