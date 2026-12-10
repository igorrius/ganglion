package agent

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/igorrius/ganglion/event"
	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/internal/text"
	"github.com/igorrius/ganglion/tool"
)

// filesRule is the core rule for files sent to the agent (R-DLV-10).
const filesRule = `A "[file came: ...]" line means the sender sent a file. A line with an id is a file you can open when the person asks about it or the request needs it: read a text file or a PDF's text with file.read (page through a long one with start and length); look at a picture, a photo or a document that is one, or a page of a PDF (a scan, a chart), with file.look when you are offered it, asking what the person wants to know; hand it to a program on this machine with host.exec as the whole argument file:<id> (file file:<id> says what it is, unzip -l file:<id> lists an archive). A line without an id is a file you cannot open yet: say so, and answer what you can from their words.`

// FileRecorder records a file of a message under the node's id (files.Store).
// Recording the same file of the same message again gives the same id.
type FileRecorder interface {
	Record(ctx context.Context, it files.Item) (string, error)
}

// NoFiles is the FileRecorder of an agent with no file store: no file gets
// an id, so every file keeps the note that it cannot be opened.
type NoFiles struct{}

// Record implements FileRecorder.
func (NoFiles) Record(context.Context, files.Item) (string, error) { return "", nil }

// recordFiles returns m with each file that has a channel reference
// recorded and its ID set (R-FILE-1, R-FILE-6). A failure is logged and
// that file keeps no id, so the note says it cannot be opened: a message is
// never lost over it. The slice of m is not changed. Only an admin's turn
// records: file.read is an admin tool, so anyone else keeps the plain note.
func (a *Agent) recordFiles(ctx context.Context, t *turn, m event.Message) event.Message {
	if !t.admin || len(m.Files) == 0 {
		return m
	}
	source, conv := t.event.Source, t.event.Conv
	m.Files = slices.Clone(m.Files)
	for i, f := range m.Files {
		if f.Ref == "" {
			continue
		}
		id, err := a.d.Files.Record(ctx, files.Item{Conv: conv, MsgRef: m.Ref, Sender: m.From, Channel: source,
			ChannelRef: f.Ref, Kind: string(f.Kind), Name: f.Name, MIME: f.Type, Size: f.Size})
		if err != nil {
			a.log.Warn("agent: record file", "conv", conv, "kind", f.Kind, "err", err)
			continue
		}
		m.Files[i].ID = id
	}
	return m
}

// sourceFileName is the outside source of a file's name (R-DLV-10).
const sourceFileName = "file name"

// maxFileName caps a file's name in the note, in runes.
const maxFileName = 80

// mimeType is a MIME type as the note shows it; anything else is
// "unknown type".
var mimeType = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]{0,30}/[a-z0-9][a-z0-9.+-]{0,40}$`)

// fileNotes are the lines that tell the model which files came with a
// message. A name is the sender's text, maybe someone else's: it is
// cleaned, capped and wrapped as data, and named reports that one was
// shown, which taints the session. The note says per kind whether the
// agent can open the file (R-DLV-10, R-FILE-6, R-FILE-10): a document
// always, a photo when vision is on.
func fileNotes(fs []event.File, vision bool) (notes string, named bool) {
	var b strings.Builder
	for _, f := range fs {
		typ := strings.ToLower(f.Type)
		if !mimeType.MatchString(typ) {
			typ = "unknown type"
		}
		fmt.Fprintf(&b, "\n[file came: %s, %s, %s", fileKind(f.Kind), typ, fileSize(f.Size))
		b.WriteString(opening(f, vision))
		if name := cleanName(f.Name); name != "" {
			b.WriteString("; its name: " + tool.WrapExternal(sourceFileName, name))
			named = true
		}
		b.WriteString("]")
	}
	return b.String(), named
}

// opening is the end of a file's note that says how it opens: its id, or
// why it does not.
func opening(f event.File, vision bool) string {
	switch {
	case f.ID == "":
		return "; you cannot open files yet"
	case f.Kind == event.FileDocument, f.Kind == event.FilePhoto && vision:
		return ", id " + f.ID
	case f.Kind == event.FilePhoto:
		return "; you cannot look at pictures yet"
	}
	return "; you cannot open files yet"
}

// fileKind is the kind as the note shows it; a kind the agent does not
// know is "file".
func fileKind(k event.FileKind) string {
	switch k {
	case event.FilePhoto, event.FileDocument, event.FileAudio, event.FileVoice, event.FileVideo,
		event.FileVideoNote, event.FileAnimation, event.FileSticker:
		return string(k)
	}
	return "file"
}

// cleanName keeps a name on one line: control and other invisible
// characters become spaces, runs of space one, and it is capped.
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, s)
	return text.Truncate(strings.Join(strings.Fields(s), " "), maxFileName)
}

// fileSize is a size for people: bytes, KB, MB or GB with one decimal.
func fileSize(n int64) string {
	switch {
	case n <= 0:
		return "size unknown"
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}
