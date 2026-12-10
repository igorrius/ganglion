// Package chatlab tests the agent by talking to it (ADR-0048): a
// channel-neutral peer, scenarios as data, facts from what the node did, a
// judge for what a reply means, and a report that always shows n of n.
package chatlab

import (
	"context"
	"errors"
)

// Peer is the person's side of a conversation, on any channel. Waiting until
// the node is quiet is the node's side, so it is not here.
type Peer interface {
	Say(ctx context.Context, text string) error
	SendFile(ctx context.Context, f File) error
	// Press presses the newest button showing with label; ErrNoButton when
	// none shows, so a scenario cannot pass by pressing nothing.
	Press(ctx context.Context, label string) error
	// Reply replies with text to the newest bot message whose text holds
	// to; ErrNoMessage when none shows, so a scenario cannot pass by
	// replying to nothing.
	Reply(ctx context.Context, to, text string) error
	// Messages is everything shown to the person, oldest first, edits
	// applied. A new message always comes after the ones before it.
	Messages() []Message
}

// Kinds of file.
const (
	KindDocument = "document"
	KindPhoto    = "photo"
)

// File is a file the person sends. Its content is Text or the file Path names,
// not both; with neither, the peer gives it a fixed line of text. Size is what
// the channel says it is: the content's length when left out.
type File struct {
	Kind    string `yaml:"kind"` // KindDocument or KindPhoto
	Name    string `yaml:"name"`
	Type    string `yaml:"type"` // MIME type
	Size    int64  `yaml:"size"`
	Caption string `yaml:"caption"`
	Text    string `yaml:"text"` // the content, inline
	Path    string `yaml:"file"` // the content, a file under the scenario's directory
	// Album sends these files as one album (a media group): the other fields
	// of this File are then only its Caption, shown on the first item.
	Album []File `yaml:"album"`
	// Data is the content, read by LoadScenario from Text or Path; nil for none.
	Data []byte `yaml:"-" json:"-"`
}

// Attachment is a file shown with a message.
type Attachment struct {
	Kind string // KindPhoto or KindDocument
	Name string
	Size int
}

// Message is one message as the person sees it now.
type Message struct {
	Text     string
	Buttons  []string // labels, in order
	Files    []Attachment
	Replaced bool // edited after it was first shown
}

// ErrNoButton is returned by Press when no button with the label shows.
var ErrNoButton = errors.New("chatlab: no such button is showing")

// ErrNoMessage is returned by Reply when no bot message holds the text.
var ErrNoMessage = errors.New("chatlab: no such message is showing")

// Do makes the peer do what a say, send, press or reply step says.
func Do(ctx context.Context, p Peer, s Step) error {
	switch {
	case s.Say != "":
		return p.Say(ctx, s.Say)
	case s.Press != "":
		return p.Press(ctx, s.Press)
	case s.Send != nil:
		return p.SendFile(ctx, *s.Send)
	case s.Reply != nil:
		return p.Reply(ctx, s.Reply.To, s.Reply.Say)
	}
	return errors.New("chatlab: this step is not the peer's")
}
