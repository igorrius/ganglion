package builtin_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/tool"
	"github.com/igorrius/ganglion/tool/builtin"
	"golang.org/x/text/encoding/charmap"
)

// fakeFiles holds file bytes by conversation and id, and can fail.
type fakeFiles struct {
	data map[string][]byte // "conv/id"
	err  error
}

type nopCloser struct{ io.ReadSeeker }

func (nopCloser) Close() error { return nil }

func (f *fakeFiles) Open(_ context.Context, conv, id string) (files.Opened, error) {
	if f.err != nil {
		return files.Opened{}, f.err
	}
	b, ok := f.data[conv+"/"+id]
	if !ok {
		return files.Opened{}, files.ErrNotFound
	}
	return files.Opened{Size: int64(len(b)), Body: nopCloser{bytes.NewReader(b)}}, nil
}

// readFile runs file.read in conversation telegram:42 over one file "f1".
func readFile(t *testing.T, content []byte, args string) (tool.Result, error) {
	t.Helper()
	ff := &fakeFiles{data: map[string][]byte{"telegram:42/f1": content}}
	return builtin.NewFileRead(ff).Run(context.Background(), call("file.read", args))
}

func mustRead(t *testing.T, content []byte, args string) tool.Result {
	t.Helper()
	res, err := readFile(t, content, args)
	if err != nil {
		t.Fatalf("file.read %s: %v", args, err)
	}
	return res
}

func TestFileReadSpec(t *testing.T) {
	s := builtin.NewFileRead(&fakeFiles{}).Spec()
	if s.Name != "file.read" || s.Class != tool.ClassExternal || s.Policy != tool.PolicyAuto || !s.AdminOnly || s.Description == "" {
		t.Fatalf("spec = %+v", s)
	}
	for _, want := range []string{`"additionalProperties":false`, `"maximum":32000`, `"required":["id"]`} {
		if !strings.Contains(string(s.InputSchema), want) {
			t.Errorf("schema lacks %s: %s", want, s.InputSchema)
		}
	}
}

func TestFileReadUTF8AndBOM(t *testing.T) {
	for name, in := range map[string][]byte{
		"plain": []byte("a,b\nпривіт,мир\n"),
		"bom":   append([]byte{0xEF, 0xBB, 0xBF}, "a,b\nпривіт,мир\n"...),
	} {
		res := mustRead(t, in, `{"id":"f1"}`)
		if !res.External {
			t.Errorf("%s: result is not external", name)
		}
		if !strings.HasPrefix(res.Text, "file f1: characters 0–15 of 15\n") || !strings.HasSuffix(res.Text, "a,b\nпривіт,мир\n") {
			t.Errorf("%s: text = %q", name, res.Text)
		}
		if strings.ContainsRune(res.Text, 0xFEFF) {
			t.Errorf("%s: the BOM stayed", name)
		}
	}
}

func TestFileReadWindows1251(t *testing.T) {
	const line = "Привет, мир! Это строка в старой кодировке."
	enc, err := charmap.Windows1251.NewEncoder().String(line)
	if err != nil {
		t.Fatal(err)
	}
	res := mustRead(t, []byte(enc), `{"id":"f1"}`)
	if !strings.HasSuffix(res.Text, "\n\n"+line) {
		t.Fatalf("text = %q", res.Text)
	}
}

func TestFileReadRefusesNotText(t *testing.T) {
	ctrl := strings.Repeat("a", 90) + strings.Repeat("\x01", 10)
	for name, in := range map[string][]byte{
		"NUL":          []byte("PK\x03\x04\x00\x00data"),
		"control":      []byte(ctrl),
		"1251 control": append([]byte{0xCF, 0xF0, 0xE8}, bytes.Repeat([]byte{0x02}, 20)...),
	} {
		_, err := readFile(t, in, `{"id":"f1"}`)
		if err == nil || err.Error() != "file.read: not a text file" {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestFileReadAcceptsAnsiColouredLog(t *testing.T) {
	log := "\x1b[32mINFO\x1b[0m started\n\x1b[31mERROR\x1b[0m failed\tretry\r\n"
	res := mustRead(t, []byte(log), `{"id":"f1"}`)
	if !strings.HasSuffix(res.Text, log) {
		t.Fatalf("text = %q", res.Text)
	}
}

func TestFileReadPaging(t *testing.T) {
	content := []byte(strings.Repeat("я", 50))
	res := mustRead(t, content, `{"id":"f1","start":10,"length":20}`)
	head, body, _ := strings.Cut(res.Text, "\n\n")
	if head != "file f1: characters 10–30 of 50; more follows, read on with start 30" || body != strings.Repeat("я", 20) {
		t.Fatalf("page = %q", res.Text)
	}
	last := mustRead(t, content, `{"id":"f1","start":30}`)
	if head, _, _ := strings.Cut(last.Text, "\n\n"); head != "file f1: characters 30–50 of 50" {
		t.Fatalf("last page header = %q", head)
	}
	big := mustRead(t, []byte(strings.Repeat("x", 40000)), `{"id":"f1"}`)
	if head, body, _ := strings.Cut(big.Text, "\n\n"); len(body) != 32000 || !strings.Contains(head, "0–32000 of 40000") || !strings.Contains(head, "start 32000") {
		t.Fatalf("big page header = %q, body %d", head, len(body))
	}
	empty := mustRead(t, nil, `{"id":"f1"}`)
	if !strings.HasPrefix(empty.Text, "file f1: characters 0–0 of 0") {
		t.Fatalf("empty = %q", empty.Text)
	}
}

func TestFileReadFixedAnswers(t *testing.T) {
	const channelText = "telegram: bot token 123:SECRET refused at https://api.example/file/x"
	for _, tc := range []struct {
		name string
		args string
		open error
		want string
	}{
		{"not found", `{"id":"nope"}`, nil, "file.read: no such file in this conversation"},
		{"too big", `{"id":"f1"}`, files.ErrTooBig, "file.read: the file is over the size limit and is not fetched"},
		{"unavailable", `{"id":"f1"}`, fmt.Errorf("%w: %s", files.ErrUnavailable, channelText), "file.read: the file cannot be fetched now, try later"},
		{"other store error", `{"id":"f1"}`, errors.New(channelText), "file.read: the file cannot be read now, try later"},
		{"start beyond", `{"id":"f1","start":99}`, nil, "file.read: start is beyond the end of the file"},
		{"start at end", `{"id":"f1","start":3}`, nil, "file.read: start is beyond the end of the file"},
	} {
		ff := &fakeFiles{data: map[string][]byte{"telegram:42/f1": []byte("abc")}, err: tc.open}
		res, err := builtin.NewFileRead(ff).Run(context.Background(), call("file.read", tc.args))
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
		if strings.Contains(res.Text+fmt.Sprint(err), "SECRET") || strings.Contains(res.Text+fmt.Sprint(err), "api.example") {
			t.Errorf("%s: the channel's text reached the model", tc.name)
		}
	}
}

func TestFileReadBadArguments(t *testing.T) {
	for _, args := range []string{`{}`, `{"id":""}`, `not json`, `{"id":"f1","start":-1}`, `{"id":"f1","length":0}`, `{"id":"f1","length":32001}`} {
		if _, err := readFile(t, []byte("abc"), args); err == nil || !strings.Contains(err.Error(), "arguments") {
			t.Errorf("%s: err = %v", args, err)
		}
	}
}

// A file of another conversation is "no such file", the same answer as for
// an id that does not exist.
func TestFileReadOtherConversation(t *testing.T) {
	ff := &fakeFiles{data: map[string][]byte{"telegram:99/f1": []byte("secret")}}
	c := call("file.read", `{"id":"f1"}`) // conversation telegram:42
	_, err := builtin.NewFileRead(ff).Run(context.Background(), c)
	if err == nil || err.Error() != "file.read: no such file in this conversation" {
		t.Fatalf("err = %v", err)
	}
}
