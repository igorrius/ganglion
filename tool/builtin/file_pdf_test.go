package builtin_test

import (
	"context"
	"strings"
	"testing"

	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/pdf"
	"github.com/igorrius/ganglion/tool/builtin"
)

// fakePDF answers Text and Page from its fields and records the calls.
type fakePDF struct {
	text  string
	page  []byte
	err   error
	pages []int
	convs []string
}

func (p *fakePDF) Text(_ context.Context, conv, _ string) (string, error) {
	p.convs = append(p.convs, conv)
	return p.text, p.err
}

func (p *fakePDF) Page(_ context.Context, conv, _ string, n int) ([]byte, error) {
	p.convs, p.pages = append(p.convs, conv), append(p.pages, n)
	return p.page, p.err
}

var pdfBytes = []byte("%PDF-1.7\n%binary\x00\x01\x02 stream")

func readPDF(t *testing.T, p *fakePDF, args string) (string, error) {
	t.Helper()
	ff := &fakeFiles{data: map[string][]byte{"telegram:42/f1": pdfBytes}}
	res, err := builtin.NewFileRead(ff, builtin.WithPDFText(p)).Run(context.Background(), call("file.read", args))
	if err == nil && !res.External {
		t.Fatal("a PDF's text is not outside content")
	}
	return res.Text, err
}

// A PDF's text is read as a text file: paged, outside content (R-FILE-16).
func TestFileReadReadsAPDFsText(t *testing.T) {
	p := &fakePDF{text: "Итого к оплате: 8 900 грн\f"}
	got, err := readPDF(t, p, `{"id":"f1","length":6}`)
	if err != nil || !strings.HasPrefix(got, "file f1: characters 0–6 of 26; more follows") || !strings.HasSuffix(got, "Итого ") {
		t.Fatalf("%q, %v", got, err)
	}
	if p.convs[0] != "telegram:42" {
		t.Fatalf("convs %v", p.convs)
	}
}

func TestFileReadPDFFixedAnswers(t *testing.T) {
	for name, c := range map[string]struct {
		p    *fakePDF
		want string
	}{
		"scan":       {&fakePDF{text: " \f\n"}, "no text layer, it is a scan; look at its pages with file.look and page"},
		"encrypted":  {&fakePDF{err: pdf.ErrEncrypted}, "encrypted and needs a password"},
		"no program": {&fakePDF{err: pdf.ErrNoProgram}, "pdftotext and pdftoppm are not installed on this machine; the owner installs the poppler-utils package"},
		"no sandbox": {&fakePDF{err: pdf.ErrNoSandbox}, "the command sandbox is off"},
		"timeout":    {&fakePDF{err: pdf.ErrTimeout}, "too large or complex"},
		"damaged":    {&fakePDF{err: pdf.ErrFailed}, "damaged"},
		"fetch":      {&fakePDF{err: files.ErrUnavailable}, "file.read: the file cannot be fetched now"},
	} {
		if _, err := readPDF(t, c.p, `{"id":"f1"}`); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A node without poppler says so.
	ff := &fakeFiles{data: map[string][]byte{"telegram:42/f1": pdfBytes}}
	if _, err := builtin.NewFileRead(ff).Run(context.Background(), call("file.read", `{"id":"f1"}`)); err == nil || !strings.Contains(err.Error(), "poppler-utils") {
		t.Fatalf("no reader: %v", err)
	}
}

// A PDF's page goes through the vision path, the page the model asked
// for, 1 by default; page on a picture is refused (R-FILE-18).
func TestFileLookAtAPDFPage(t *testing.T) {
	ff := &fakeFiles{data: map[string][]byte{"telegram:42/f1": pdfBytes, "telegram:42/f2": tinyPNG(t)}}
	p, l := &fakePDF{page: tinyPNG(t)}, &fakeLooker{answer: "SCANNED READING 7781"}
	look := builtin.NewFileLook(ff, l, builtin.WithPDFPages(p))
	res, err := look.Run(context.Background(), call("file.look", `{"id":"f1","question":"what does it read?","page":3}`))
	if err != nil || !res.External || !strings.HasPrefix(res.Text, "file f1 page 3 as a vision model sees it") || p.pages[0] != 3 {
		t.Fatalf("%+v, %v, pages %v", res, err, p.pages)
	}
	if l.got[0].Image.MIME != "image/png" {
		t.Fatalf("image %+v", l.got[0].Image.MIME)
	}
	if _, err := look.Run(context.Background(), call("file.look", `{"id":"f1","question":"q"}`)); err != nil || p.pages[1] != 1 {
		t.Fatalf("default page: %v, %v", err, p.pages)
	}
	if _, err := look.Run(context.Background(), call("file.look", `{"id":"f2","question":"q","page":2}`)); err == nil || !strings.Contains(err.Error(), "page is for a PDF") {
		t.Fatalf("page on a picture: %v", err)
	}
	p.err = pdf.ErrNoPage
	if _, err := look.Run(context.Background(), call("file.look", `{"id":"f1","question":"q","page":9}`)); err == nil || !strings.Contains(err.Error(), "file.look: the PDF has no such page") {
		t.Fatalf("no page: %v", err)
	}
	if _, err := look.Run(context.Background(), call("file.look", `{"id":"f1","question":"q","page":0}`)); err == nil || !strings.Contains(err.Error(), "arguments") {
		t.Fatalf("page 0: %v", err)
	}
}
