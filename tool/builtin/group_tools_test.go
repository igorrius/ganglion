package builtin_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/igorrius/ganglion/tool"
	"github.com/igorrius/ganglion/tool/builtin"
)

// shopSpecs is a server with two reading tools, a long one and one that
// changes something.
func shopSpecs(name string) (tool.Spec, bool) {
	s, ok := map[string]tool.Spec{
		"shop.search":   {Shareable: true},
		"shop.receipts": {Shareable: true},
		"shop.long":     {Shareable: true, InputSchema: json.RawMessage(strings.Repeat(" ", 49<<10))},
		"shop.buy":      {},
	}[name]
	s.Name = name
	return s, ok
}

func groupTools(t *testing.T) (*routingFake, builtin.Routing, tool.Handler) {
	t.Helper()
	f := family()
	r := routingOf(f)
	r.Specs = shopSpecs
	return f, r, handlerOf(t, r.Tools(), "group.tools")
}

// group.tools asks with the group's title and every tool, writes the whole
// list, and an empty one closes them (R-DLV-22).
func TestGroupToolsSetsTheList(t *testing.T) {
	f, r, h := groupTools(t)
	c := routeCall("group.tools", `{"group":"`+forum+`","tools":["shop.search","shop.receipts","shop.search"]}`)
	q, err := ask(t, h, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`Family \*one\*`, "`shop.receipts`, `shop.search`"} {
		if !strings.Contains(q, want) {
			t.Errorf("the question lacks %q: %q", want, q)
		}
	}
	if _, err := h.Run(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if got := f.groups[0].Tools; !slices.Equal(got, []string{"shop.receipts", "shop.search"}) {
		t.Fatalf("tools %q", got)
	}
	list, err := handlerOf(t, r.Tools(), "destination.list").Run(context.Background(), routeCall("destination.list", `{}`))
	if err != nil || !strings.Contains(list.Text, forum+": shop.receipts, shop.search") {
		t.Fatalf("destination.list does not show them: %v\n%s", err, list.Text)
	}
	none := routeCall("group.tools", `{"group":"`+forum+`","tools":[]}`)
	if q, err := ask(t, h, none); err != nil || !strings.Contains(q, "Close") {
		t.Fatalf("question %q, %v", q, err)
	}
	if _, err := h.Run(context.Background(), none); err != nil || len(f.groups[0].Tools) != 0 {
		t.Fatalf("tools %q, %v", f.groups[0].Tools, err)
	}
}

// Abuse: only a connected server's reading tools go to a connected group, and
// never from a scheduled run. The refusal names every tool that is in the way.
func TestGroupToolsRefuses(t *testing.T) {
	f, _, h := groupTools(t)
	for name, tc := range map[string]struct{ args, says string }{
		"tools that cannot be opened": {`{"group":"` + forum + `","tools":["shop.search","shop.buy","host.exec"]}`, "host.exec, shop.buy"},
		"too long":                    {`{"group":"` + forum + `","tools":["shop.long"]}`, "too long"},
		"a topic":                     {`{"group":"` + k7 + `","tools":["shop.search"]}`, "group"},
		"an unknown group":            {`{"group":"telegram:-1002","tools":["shop.search"]}`, "not connected"},
		"an unknown argument":         {`{"group":"` + forum + `","tools":[],"all":true}`, "arguments"},
	} {
		if _, err := ask(t, h, routeCall("group.tools", tc.args)); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: asked, %v", name, err)
		}
		if _, err := h.Run(context.Background(), routeCall("group.tools", tc.args)); err == nil {
			t.Errorf("%s was written", name)
		}
	}
	c := routeCall("group.tools", `{"group":"`+forum+`","tools":["shop.search"]}`)
	c.Grant = &tool.Grant{Tools: []string{"group.tools"}}
	if _, err := h.Run(context.Background(), c); err == nil {
		t.Error("a scheduled run opened a tool to a group")
	}
	if len(f.groups[0].Tools) != 0 {
		t.Fatalf("tools %q", f.groups[0].Tools)
	}
}
