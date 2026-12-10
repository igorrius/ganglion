package builtin

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/igorrius/ganglion/files"
	"github.com/igorrius/ganglion/host"
	"github.com/igorrius/ganglion/hostcmd"
	"github.com/igorrius/ganglion/texts"
	"github.com/igorrius/ganglion/tool"
)

// lender lends the files it holds by "conv/id", and records what it lent
// and got back.
type lender struct {
	names    map[string]string // "conv/id" → the sender's name
	lent     []string
	returned []string
	fail     error
}

func (l *lender) Lend(_ context.Context, conv, id string) (files.Lent, error) {
	if l.fail != nil {
		return files.Lent{}, l.fail
	}
	name, ok := l.names[conv+"/"+id]
	if !ok {
		return files.Lent{}, files.ErrNotFound
	}
	l.lent = append(l.lent, id)
	dir := "/data/lend/" + id
	return files.Lent{ID: id, Name: name, Dir: dir, Path: dir + "/" + files.LentName(name, nil)}, nil
}

func (l *lender) Return(lt files.Lent) error {
	l.returned = append(l.returned, lt.ID)
	return nil
}

func (l *lender) Get(_ context.Context, conv, id string) (files.File, error) {
	name, ok := l.names[conv+"/"+id]
	if !ok {
		return files.File{}, files.ErrNotFound
	}
	return files.File{ID: id, Name: name}, nil
}

func lending(l *lender) HostExecOption { return WithLending(l, l, slog.New(slog.DiscardHandler)) }

func fileCall(argv ...string) tool.Call {
	return tool.Call{TurnID: "e1", N: 1, Conv: "telegram:1", Args: execArgs(argv...)}
}

// file:<id> becomes the lent copy's path, its folder is granted for reading,
// and the copy goes back when the runner releases it (ADR-0121).
func TestHostExecLendsAFileByItsID(t *testing.T) {
	cs := &commands{answer: host.Answer{Done: true, Job: host.Job{Text: "exit 0 after 1ms\nZip archive data"}}}
	l := &lender{names: map[string]string{"telegram:1/f3k9x2ma": "../-rf report.zip"}}
	h := NewHostExec(cs, noIgnored{}, open(true), "/h", lending(l))
	if _, err := h.Run(context.Background(), fileCall("file", "file:f3k9x2ma", "file:f3k9x2ma")); err != nil {
		t.Fatal(err)
	}
	q := cs.got[0]
	want := "/data/lend/f3k9x2ma/rf_report.zip"
	if !slices.Equal(q.Argv, []string{"file", want, want}) || !slices.Equal(q.Read, []string{"/data/lend/f3k9x2ma"}) {
		t.Fatalf("request = %+v", q)
	}
	if !slices.Equal(l.lent, []string{"f3k9x2ma"}) || len(l.returned) != 0 {
		t.Fatalf("lent %v, returned %v before the release", l.lent, l.returned)
	}
	q.Release()
	if !slices.Equal(l.returned, []string{"f3k9x2ma"}) {
		t.Fatalf("returned %v", l.returned)
	}
}

// The token never changes the class: file file:<id> is read like file x,
// unzip file:<id> needs a press like unzip x, and only a whole argument is
// a token.
func TestTheFileTokenKeepsTheClass(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want hostcmd.Class
	}{
		{[]string{"file", "file:f3k9x2ma"}, hostcmd.Read},
		{[]string{"unzip", "file:f3k9x2ma"}, hostcmd.Classify([]string{"unzip", "x"}).Class},
		{[]string{"rm", "file:f3k9x2ma"}, hostcmd.Classify([]string{"rm", "x"}).Class},
	} {
		if got := hostcmd.Classify(c.argv).Class; got != c.want {
			t.Errorf("%v: %v, want %v", c.argv, got, c.want)
		}
	}
	if ids := fileIDs([]string{"x", "--in=file:f3k9x2ma", "file:F3K9X2MA", "file:f3k9x2m", "file:f3k9x2ma"}); !slices.Equal(ids, []string{"f3k9x2ma"}) {
		t.Fatalf("ids = %v", ids)
	}
}

// A command that needs a press lends nothing until it may run: a refused
// call fetches no file.
func TestHostExecLendsOnlyWhatMayRun(t *testing.T) {
	l := &lender{names: map[string]string{"telegram:1/f3k9x2ma": "a.zip"}}
	h := NewHostExec(&commands{}, noIgnored{}, open(true), "/h", lending(l))
	if _, err := h.Run(context.Background(), fileCall("unzip", "file:f3k9x2ma")); !errors.Is(err, errUnapproved) || len(l.lent) != 0 {
		t.Fatalf("err = %v, lent %v", err, l.lent)
	}
}

// Another conversation's file, or one that cannot be fetched, gets a fixed
// answer, runs nothing and leaves nothing lent.
func TestHostExecRefusesAFileItCannotLend(t *testing.T) {
	for name, c := range map[string]struct {
		l    *lender
		want string
	}{
		"other chat": {&lender{names: map[string]string{"telegram:2/f3k9x2ma": "a.zip"}}, "file:f3k9x2ma: no such file in this conversation"},
		"too big":    {&lender{fail: files.ErrTooBig}, "over the size limit"},
		"gone":       {&lender{fail: files.ErrUnavailable}, "cannot be fetched now"},
	} {
		cs := &commands{}
		h := NewHostExec(cs, noIgnored{}, open(true), "/h", lending(c.l))
		_, err := h.Run(context.Background(), fileCall("file", "file:f3k9x2ma"))
		if err == nil || !strings.Contains(err.Error(), c.want) || len(cs.got) != 0 {
			t.Errorf("%s: err = %v, ran %d", name, err, len(cs.got))
		}
	}
	// The second file fails: the first one goes back at once.
	l := &lender{names: map[string]string{"telegram:1/f3k9x2ma": "a.zip"}}
	h := NewHostExec(&commands{}, noIgnored{}, open(true), "/h", lending(l))
	if _, err := h.Run(context.Background(), fileCall("file", "file:f3k9x2ma", "file:fzzzzzzz")); err == nil || !slices.Equal(l.returned, []string{"f3k9x2ma"}) {
		t.Fatalf("err = %v, returned %v", err, l.returned)
	}
}

// A plan or a grant that lists a command with file:<id> approves that file
// only: another id is another command.
func TestAGrantWithAFileApprovesThatFileOnly(t *testing.T) {
	l := &lender{names: map[string]string{"telegram:1/f3k9x2ma": "a.zip", "telegram:1/fzzzzzzz": "b.zip"}}
	h := NewHostExec(&commands{answer: host.Answer{Done: true}}, noIgnored{}, open(true), "/h", lending(l))
	g := &tool.Grant{Tools: []string{HostExecTool}, Commands: []tool.Command{{Argv: []string{"unzip", "-l", "file:f3k9x2ma"}}}}
	c := fileCall("unzip", "-l", "file:f3k9x2ma")
	c.Grant = g
	if _, err := h.Run(context.Background(), c); err != nil {
		t.Fatalf("the granted file: %v", err)
	}
	c = fileCall("unzip", "-l", "file:fzzzzzzz")
	c.Grant = g
	if _, err := h.Run(context.Background(), c); !errors.Is(err, tool.ErrOutOfGrant) {
		t.Fatalf("another file: %v", err)
	}
}

// The press names the file the person sent: `file:<id>` = `<name>`, the name
// escaped so it cannot hide text or break the line.
func TestHostExecQuestionNamesTheFile(t *testing.T) {
	l := &lender{names: map[string]string{"telegram:1/f3k9x2ma": "report `x`\nfinal.zip"}}
	h := NewHostExec(&commands{}, noIgnored{}, open(true), "/h", lending(l))
	q, err := h.Question(context.Background(), tool.Call{Conv: "telegram:1", Speak: texts.Speaker{}, Args: execArgs("unzip", "-l", "file:f3k9x2ma")})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(q, "`unzip -l file:f3k9x2ma` (`file:f3k9x2ma` = ") || strings.Contains(q, "x`\nfinal") {
		t.Fatalf("question:\n%s", q)
	}
	q, _ = h.Question(context.Background(), tool.Call{Conv: "telegram:2", Speak: texts.Speaker{}, Args: execArgs("unzip", "-l", "file:f3k9x2ma")})
	if strings.Contains(q, "report") {
		t.Fatalf("another chat's file name shown:\n%s", q)
	}
}

func TestHostExecDescribesTheFileToken(t *testing.T) {
	d := NewHostExec(&commands{}, noIgnored{}, open(true), "/h").Spec().Description
	if !strings.Contains(d, "file:<id>") {
		t.Fatal(d)
	}
}
