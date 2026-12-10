package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/internal/text"
	"github.com/igorrius/ganglion/pdf"
	"github.com/igorrius/ganglion/provider"
	"github.com/igorrius/ganglion/tool"
	"github.com/igorrius/ganglion/vision"
)

// Looker asks a vision model one question about a picture (vision.Looker).
type Looker interface {
	Look(ctx context.Context, r vision.Request) (string, error)
}

const (
	// maxQuestion caps file.look's question, in runes.
	maxQuestion = 1000
	// maxLookAnswer caps the vision model's answer the chat model reads.
	maxLookAnswer = 8000
)

// The answers file.look gives the model: fixed English texts, as file.read's
// (R-FILE-3, R-FILE-8).
var (
	errLookNotFound    = errors.New("file.look: no such file in this conversation")
	errLookTooBig      = errors.New("file.look: the file is over the size limit and is not fetched")
	errLookUnavailable = errors.New("file.look: the file cannot be fetched now, try later")
	errLookStore       = errors.New("file.look: the file cannot be read now, try later")
	errLookNotPicture  = errors.New("file.look: not a picture (JPEG, PNG, WebP or GIF); a text file is read with file.read")
	errLookTooLarge    = errors.New("file.look: the picture is over 40 megapixels and is not looked at")
	errLookNoModel     = errors.New("file.look: no vision model may see this picture in this session")
	errLookNoAnswer    = errors.New("file.look: the vision model did not answer, try later")
	errLookArgs        = errors.New(`file.look: arguments: want {"id": "…", "question": "…", "page": 1}`)
	errLookPageNotPDF  = errors.New("file.look: page is for a PDF; this file is not one")
)

// FileLook is the file.look tool (R-FILE-7, ADR-0120): a vision model's
// answer to a question about a picture sent in this conversation, as
// outside content, which taints the session.
type FileLook struct {
	opener FileOpener
	looker Looker
	pages  PDFPage
}

// FileLookOption changes file.look.
type FileLookOption func(*FileLook)

// WithPDFPages lets file.look look at a page of a PDF, rendered through p
// (R-FILE-18, ADR-0122).
func WithPDFPages(p PDFPage) FileLookOption { return func(f *FileLook) { f.pages = p } }

// NewFileLook returns file.look over o and l.
func NewFileLook(o FileOpener, l Looker, opts ...FileLookOption) *FileLook {
	f := &FileLook{opener: o, looker: l, pages: NoPDF{}}
	for _, opt := range opts {
		opt(f)
	}
	return f
}

// Spec describes file.look.
func (*FileLook) Spec() tool.Spec {
	return tool.Spec{
		Name: "file.look",
		Description: "Look at a picture that was sent in this conversation (a photo, or a document that is a JPEG, PNG, WebP or GIF), " +
			"by the id in its \"[file came: …]\" line. A vision model answers your question about it: ask exactly what the person wants to know " +
			"(\"what is the reading on the meter?\", \"what does the error on this screen say?\"). Ask again for another detail. " +
			"For a PDF, page picks the page to look at (1 if not given): a scan, or a chart or table file.read does not show.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"id":{"type":"string","description":"the file's id from its \"[file came: …]\" line"},` +
			`"question":{"type":"string","minLength":1,"maxLength":1000,"description":"what to find out from the picture"},` +
			`"page":{"type":"integer","minimum":1,"description":"for a PDF: the page to look at, 1 if not given"}},` +
			`"required":["id","question"],"additionalProperties":false}`),
		Class:     tool.ClassExternal,
		Policy:    tool.PolicyAuto,
		AdminOnly: true,
	}
}

// Run looks at the picture. Only a file of the call's own conversation
// opens; a local-only session's picture goes to local models only.
func (f *FileLook) Run(ctx context.Context, c tool.Call) (tool.Result, error) {
	var a struct {
		ID       string `json:"id"`
		Question string `json:"question"`
		Page     *int   `json:"page"`
	}
	if err := json.Unmarshal(c.Args, &a); err != nil || strings.TrimSpace(a.ID) == "" ||
		strings.TrimSpace(a.Question) == "" || utf8.RuneCountInString(a.Question) > maxQuestion || (a.Page != nil && *a.Page < 1) {
		return tool.Result{}, errLookArgs
	}
	img, err := f.picture(ctx, c.Conv, a.ID, a.Page)
	if err != nil {
		return tool.Result{}, err
	}
	answer, err := f.looker.Look(ctx, vision.Request{Image: img, Question: a.Question, LocalOnly: c.LocalOnly})
	switch {
	case ctx.Err() != nil:
		return tool.Result{}, ctx.Err()
	case errors.Is(err, vision.ErrNoModel):
		return tool.Result{}, errLookNoModel
	case err != nil:
		return tool.Result{}, errLookNoAnswer
	}
	what := "file " + a.ID
	if a.Page != nil {
		what += " page " + strconv.Itoa(*a.Page)
	}
	head := what + " as a vision model sees it, asked: " + text.Truncate(a.Question, 200)
	return tool.Result{Text: head + "\n\n" + text.Truncate(answer, maxLookAnswer), External: true}, nil
}

// picture fetches the file and prepares it for the model: the bytes decide
// whether it is a picture or a PDF, whose page is rendered in the sandbox
// first; either way the size is checked from the header before a decode.
func (f *FileLook) picture(ctx context.Context, conv, id string, page *int) (img provider.Image, err error) {
	o, err := f.opener.Open(ctx, conv, id)
	if err != nil {
		return img, lookOpenError(ctx, err)
	}
	defer func() { _ = o.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(o.Body, o.Size))
	if err != nil {
		return img, errLookUnavailable
	}
	switch {
	case pdf.IsPDF(b):
		n := 1
		if page != nil {
			n = *page
		}
		if b, err = f.pages.Page(ctx, conv, id, n); err != nil {
			return img, pdfError(ctx, "file.look", err)
		}
	case page != nil:
		return img, errLookPageNotPDF
	}
	img, err = vision.Prepare(b)
	switch {
	case errors.Is(err, vision.ErrTooLarge):
		return img, errLookTooLarge
	case err != nil:
		return img, errLookNotPicture
	}
	return img, nil
}

// lookOpenError turns the store's error into the model's fixed text; a
// cancelled call stays cancelled.
func lookOpenError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, files.ErrNotFound):
		return errLookNotFound
	case errors.Is(err, files.ErrTooBig):
		return errLookTooBig
	case errors.Is(err, files.ErrUnavailable):
		return errLookUnavailable
	}
	return errLookStore
}
