package chatlab

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/igorrius/ganglion/transport/telegram/telegramtest"
)

// labFile is the start of the Bot API id of every file a lab peer sends;
// a number follows, so each file has its own bytes.
const labFile = "lab-file"

// labFileText is what a file a lab peer sends holds when the scenario gives
// no content.
const labFileText = "Lab file: no content was given.\n"

// The other listed person of a scenario's Writing.
const (
	labOther     = 43
	labOtherName = "Ann"
)

// Telegram is the Peer of a chat with the fake Bot API: the node's real
// Telegram adapter talks to the same fake.
type Telegram struct {
	fake  *telegramtest.Server
	chat  int64
	name  string
	last  atomic.Int64 // the newest update this peer added
	file  atomic.Int64 // how many files this peer sent
	album atomic.Int64 // how many albums this peer sent
}

// NewTelegram returns the person named name in chat, on fake.
func NewTelegram(fake *telegramtest.Server, chat int64, name string) *Telegram {
	return &Telegram{fake: fake, chat: chat, name: name}
}

// Say implements Peer.
func (p *Telegram) Say(_ context.Context, text string) error {
	p.last.Store(p.fake.AddMessage(telegramtest.Incoming{ChatID: p.chat, UserID: p.chat, Name: p.name, Text: text}))
	return nil
}

// Write adds a message that a script step says someone wrote (Writing).
func (p *Telegram) Write(w Writing) {
	in := telegramtest.Incoming{ChatID: p.chat, UserID: p.chat, Name: p.name, Text: w.Text}
	if w.Forwarded {
		in.Extra = map[string]any{"forward_origin": map[string]any{"type": "hidden_user", "date": 1, "sender_user_name": "Eve"}}
	}
	if w.Other {
		in.UserID, in.Name = labOther, labOtherName
	}
	p.last.Store(p.fake.AddMessage(in))
}

// SendFile implements Peer.
func (p *Telegram) SendFile(ctx context.Context, f File) error {
	if len(f.Album) > 0 {
		return p.sendAlbum(ctx, f)
	}
	return p.sendOne(f, nil)
}

// sendAlbum sends the items one after another with no pause, sharing one
// media_group_id, as Telegram delivers an album; the caption is the first
// item's.
func (p *Telegram) sendAlbum(_ context.Context, f File) error {
	group := fmt.Sprintf("lab-album-%d", p.album.Add(1))
	for i, it := range f.Album {
		it.Caption = ""
		if i == 0 {
			it.Caption = f.Caption
		}
		if err := p.sendOne(it, map[string]any{"media_group_id": group}); err != nil {
			return err
		}
	}
	return nil
}

// sendOne sends one file; extra are more fields of the message.
func (p *Telegram) sendOne(f File, more map[string]any) error {
	id := fmt.Sprintf("%s-%d", labFile, p.file.Add(1))
	data := f.Data
	if data == nil {
		data = []byte(labFileText)
	}
	if f.Size == 0 && f.Data != nil {
		f.Size = int64(len(data))
	}
	var extra map[string]any
	switch f.Kind {
	case KindDocument:
		extra = map[string]any{KindDocument: map[string]any{"file_id": id, "file_unique_id": id,
			"file_name": f.Name, "mime_type": f.Type, "file_size": f.Size}}
	case KindPhoto:
		extra = map[string]any{KindPhoto: []map[string]any{{"file_id": id, "file_unique_id": id,
			"width": 800, "height": 600, "file_size": f.Size}}}
	default:
		return fmt.Errorf("chatlab: file kind %q", f.Kind)
	}
	maps.Copy(extra, more)
	p.fake.AddFile(id, data)
	p.last.Store(p.fake.AddMessage(telegramtest.Incoming{ChatID: p.chat, UserID: p.chat, Name: p.name, Caption: f.Caption, Extra: extra}))
	return nil
}

// Downloads is how many times the node fetched a file's bytes from the fake
// Bot API (not counting getFile).
func (p *Telegram) Downloads() int { return p.fake.Calls("file") }

// Press implements Peer.
func (p *Telegram) Press(_ context.Context, label string) error {
	for _, m := range slices.Backward(p.fake.Showing()) {
		for _, b := range buttons(m.Keyboard) {
			if plainLabel(b.Text) == label {
				p.last.Store(p.fake.AddCallback(telegramtest.Callback{ChatID: m.ChatID, UserID: p.chat, Name: p.name,
					MessageID: m.MessageID, Data: b.Data}))
				return nil
			}
		}
	}
	return fmt.Errorf("%w: %q", ErrNoButton, label)
}

// Reply implements Peer: the message carries the Bot API copy of the bot's
// message it answers, as the chat shows it now.
func (p *Telegram) Reply(_ context.Context, to, text string) error {
	for _, m := range slices.Backward(p.fake.Showing()) {
		if m.ChatID != p.chat || !strings.Contains(m.Text, to) {
			continue
		}
		p.last.Store(p.fake.AddMessage(telegramtest.Incoming{ChatID: p.chat, UserID: p.chat, Name: p.name, Text: text,
			Extra: map[string]any{"reply_to_message": p.fake.ReplyTo(p.chat, m.MessageID)}}))
		return nil
	}
	return fmt.Errorf("%w: %q", ErrNoMessage, to)
}

// Messages implements Peer.
func (p *Telegram) Messages() []Message {
	edited := map[int64]bool{}
	for _, e := range p.fake.Edits() {
		edited[e.MessageID] = true
	}
	type numbered struct {
		id int64
		m  Message
	}
	var all []numbered
	for _, s := range p.fake.Showing() {
		m := Message{Text: s.Text, Replaced: edited[s.MessageID]}
		for _, b := range buttons(s.Keyboard) {
			m.Buttons = append(m.Buttons, plainLabel(b.Text))
		}
		all = append(all, numbered{s.MessageID, m})
	}
	for _, u := range p.fake.Uploads() {
		kind := KindDocument
		if u.Method == "sendPhoto" {
			kind = KindPhoto
		}
		all = append(all, numbered{u.MessageID, Message{Text: u.Caption, Files: []Attachment{{Kind: kind, Name: u.FileName, Size: len(u.Data)}}}})
	}
	slices.SortFunc(all, func(a, b numbered) int { return int(a.id - b.id) })
	out := make([]Message, len(all))
	for i, n := range all {
		out[i] = n.m
	}
	return out
}

// Taken reports whether the node has taken the last thing this peer did.
func (p *Telegram) Taken() bool { return p.fake.Confirmed() >= p.last.Load() }

type button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

// buttons reads an inline keyboard as the fake keeps it.
func buttons(keyboard string) []button {
	if keyboard == "" {
		return nil
	}
	var rows [][]button
	if err := json.Unmarshal([]byte(keyboard), &rows); err != nil {
		return nil
	}
	return slices.Concat(rows...)
}

// CheckLoopback refuses a Bot API URL that is not on this machine, by
// address, so the lab cannot reach a real bot.
func CheckLoopback(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("chatlab: Bot API URL: %w", err)
	}
	addr, err := netip.ParseAddr(u.Hostname())
	if err != nil || !addr.IsLoopback() {
		return fmt.Errorf("chatlab: Bot API URL %q is not a loopback address", rawURL)
	}
	return nil
}

// plainLabel is a button's label without the symbol code puts before it, so a scenario names a
// button by its word (R-LANG-6).
func plainLabel(label string) string {
	head, rest, ok := strings.Cut(label, " ")
	if !ok || head == "" || unicode.IsLetter([]rune(head)[0]) {
		return label
	}
	return rest
}
