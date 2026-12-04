package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/tool"
	"golang.org/x/text/encoding/charmap"
)

// FileOpener opens a file of a conversation by its id (files.Store).
type FileOpener interface {
	Open(ctx context.Context, conv, id string) (files.Opened, error)
}

// maxFileChars is the most characters one file.read call returns.
const maxFileChars = 32000

// maxControlPermille is how many control characters, per thousand runes, a
// text may hold before it is taken for a binary file: 1%.
const maxControlPermille = 10

// utf8BOM is the byte order mark some editors put at the start of a file.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// The answers file.read gives the model. They are fixed English texts: a
// model reads them and answers the person in their language, and no text of
// the channel's own error is ever put into them (R-FILE-3).
var (
	errFileNotFound    = errors.New("file.read: no such file in this conversation")
	errFileTooBig      = errors.New("file.read: the file is over the size limit and is not fetched")
	errFileUnavailable = errors.New("file.read: the file cannot be fetched now, try later")
	errFileNotText     = errors.New("file.read: not a text file")
	errFileStart       = errors.New("file.read: start is beyond the end of the file")
	errFileStore       = errors.New("file.read: the file cannot be read now, try later")
	errFileArgs        = errors.New(`file.read: arguments: want {"id": "…", "start": 0, "length": 32000}`)
)

// FileRead is the file.read tool (R-FILE-3, ADR-0119): a text file sent in
// this conversation, as outside content, which taints the session.
type FileRead struct {
	opener FileOpener
}

// NewFileRead returns file.read over o.
func NewFileRead(o FileOpener) *FileRead { return &FileRead{opener: o} }

// Spec describes file.read.
func (*FileRead) Spec() tool.Spec {
	return tool.Spec{
		Name: "file.read",
		Description: "Read a text file that was sent in this conversation, by the id in its \"[file came: …]\" line. " +
			"A long file is read in pages: start and length count characters. Returns at most " + strconv.Itoa(maxFileChars) +
			" characters and the file's total length in characters.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"id":{"type":"string","description":"the file's id from its \"[file came: …]\" line"},` +
			`"start":{"type":"integer","minimum":0,"description":"the first character to read, 0 if not given"},` +
			`"length":{"type":"integer","minimum":1,"maximum":` + strconv.Itoa(maxFileChars) +
			`,"description":"how many characters, ` + strconv.Itoa(maxFileChars) + ` if not given"}},` +
			`"required":["id"],"additionalProperties":false}`),
		Class:     tool.ClassExternal,
		Policy:    tool.PolicyAuto,
		AdminOnly: true,
	}
}

// Run reads one page of the file. Only a file of the call's own
// conversation opens: another chat's id answers as no such file.
func (f *FileRead) Run(ctx context.Context, c tool.Call) (tool.Result, error) {
	var a struct {
		ID     string `json:"id"`
		Start  *int   `json:"start"`
		Length *int   `json:"length"`
	}
	if err := json.Unmarshal(c.Args, &a); err != nil || strings.TrimSpace(a.ID) == "" {
		return tool.Result{}, errFileArgs
	}
	start, length := 0, maxFileChars
	if a.Start != nil {
		start = *a.Start
	}
	if a.Length != nil {
		length = *a.Length
	}
	if start < 0 || length < 1 || length > maxFileChars {
		return tool.Result{}, errFileArgs
	}
	content, err := f.text(ctx, c.Conv, a.ID)
	if err != nil {
		return tool.Result{}, err
	}
	return filePage(a.ID, []rune(content), start, length)
}

// text returns the file's content as text.
func (f *FileRead) text(ctx context.Context, conv, id string) (string, error) {
	o, err := f.opener.Open(ctx, conv, id)
	if err != nil {
		return "", openError(ctx, err)
	}
	defer func() { _ = o.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(o.Body, o.Size))
	if err != nil {
		return "", errFileUnavailable
	}
	return decodeText(b)
}

// openError turns the store's error into the model's fixed text; a
// cancelled call stays cancelled.
func openError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, files.ErrNotFound):
		return errFileNotFound
	case errors.Is(err, files.ErrTooBig):
		return errFileTooBig
	case errors.Is(err, files.ErrUnavailable):
		return errFileUnavailable
	}
	return errFileStore
}

// decodeText decides from the bytes whether a file is text and returns it
// as UTF-8: valid UTF-8 without a leading BOM, else Windows-1251. A NUL
// byte, or more than 1% control characters other than tab, line breaks and
// ESC (a log's colour codes), is not text.
func decodeText(b []byte) (string, error) {
	if bytes.IndexByte(b, 0) >= 0 {
		return "", errFileNotText
	}
	b = bytes.TrimPrefix(b, utf8BOM)
	s := string(b)
	if !utf8.Valid(b) {
		d, err := charmap.Windows1251.NewDecoder().Bytes(b)
		if err != nil {
			return "", errFileNotText
		}
		s = string(d)
	}
	if tooManyControls(s) {
		return "", errFileNotText
	}
	return s, nil
}

// tooManyControls reports whether more than 1% of the runes of s are
// control characters a text does not use.
func tooManyControls(s string) bool {
	total, ctrl := 0, 0
	for _, r := range s {
		total++
		if unicode.IsControl(r) && !strings.ContainsRune("\t\n\r\f\v\x1b", r) {
			ctrl++
		}
	}
	return ctrl*1000 > total*maxControlPermille
}

// filePage is the page of runes from start, at most length of them, under a
// header that names the file and the range, and says how to read on.
func filePage(id string, runes []rune, start, length int) (tool.Result, error) {
	total := len(runes)
	if start > total || (start == total && total > 0) {
		return tool.Result{}, errFileStart
	}
	end := min(start+length, total)
	head := fmt.Sprintf("file %s: characters %d–%d of %d", id, start, end, total)
	if end < total {
		head += fmt.Sprintf("; more follows, read on with start %d", end)
	}
	return tool.Result{Text: head + "\n\n" + string(runes[start:end]), External: true}, nil
}
