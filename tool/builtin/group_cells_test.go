package builtin_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/igorrius/ganglion/tool"
	"github.com/igorrius/ganglion/tool/builtin"
)

// sharedWith is a GroupCellsFunc that shows ids to the family's forum alone.
func sharedWith(ids ...string) builtin.GroupCellsFunc {
	return func(group string) ([]string, error) {
		if group == forum {
			return ids, nil
		}
		return nil, nil
	}
}

// noPick is a PickSensorsFunc for calls that must not choose anything.
func noPick(t *testing.T) builtin.PickSensorsFunc {
	return func(context.Context, string, []string) ([]string, error) {
		t.Error("sensors were picked for a call no admin asked for")
		return nil, nil
	}
}

// R-DLV-20: cells.shared answers the group's sensors and nothing else, not
// even a switch somebody put on the list by hand; a string value is outside
// content.
func TestCellsSharedReadsOnlyTheGroupsSensors(t *testing.T) {
	clock := cellsNow
	s := sensorCells(t, &clock)
	report(t, s, &clock, "demo-reader.soc", "78", cellsNow.Add(-90*time.Second))
	report(t, s, &clock, "demo-reader.mode", `"grid-tied"`, cellsNow)
	now := func() time.Time { return cellsNow }
	c := call(builtin.CellsSharedTool, `{}`)
	c.Admin, c.Group = false, forum

	res, err := builtin.NewCellsShared(s, sharedWith("demo-reader.soc", "load.boiler", "gone.cell"), noPick(t), now).Run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{"id":"demo-reader.soc","value":78,"age_s":90}]`; res.Text != want || res.External {
		t.Fatalf("got %s (external %v), want %s", res.Text, res.External, want)
	}
	res, err = builtin.NewCellsShared(s, sharedWith("demo-reader.mode"), noPick(t), now).Run(context.Background(), c)
	if err != nil || !res.External || strings.Contains(res.Text, "soc") {
		t.Fatalf("a text value: %+v, %v", res, err)
	}
}

// Abuse: a model that calls cells.shared where nothing is shown gets nothing:
// another group, a private chat, a list that cannot be read. It takes no
// argument, so a message cannot name a group or a cell.
func TestCellsSharedRefusesElsewhere(t *testing.T) {
	clock := cellsNow
	s := sensorCells(t, &clock)
	h := builtin.NewCellsShared(s, sharedWith("demo-reader.soc"), noPick(t), time.Now)
	for _, group := range []string{"", "telegram:-1002"} {
		c := call(builtin.CellsSharedTool, `{}`)
		c.Group = group
		if res, err := h.Run(context.Background(), c); !errors.Is(err, tool.ErrForbidden) {
			t.Errorf("group %q: %+v, %v", group, res, err)
		}
	}
	broken := builtin.NewCellsShared(s, func(string) ([]string, error) { return nil, errors.New("bad file") }, noPick(t), time.Now)
	c := call(builtin.CellsSharedTool, `{}`)
	c.Group = forum
	if _, err := broken.Run(context.Background(), c); err == nil {
		t.Error("an unreadable list showed something")
	}
	if err := tool.CheckArgs(h.Spec(), json.RawMessage(`{"group":"`+forum+`"}`)); err == nil {
		t.Error("cells.shared takes a group from the model")
	}
}

// R-DLV-21: for an admin's own message the tool also reads the sensors picked
// for it, out of the home's sensors alone, beside the group's own list. With a
// failed pick the group's own stay; without them it is an error.
func TestCellsSharedReadsWhatTheAdminAsksAbout(t *testing.T) {
	clock := cellsNow
	s := sensorCells(t, &clock)
	report(t, s, &clock, "demo-reader.soc", "78", cellsNow)
	report(t, s, &clock, "demo-reader.mode", `"grid-tied"`, cellsNow)
	now := func() time.Time { return cellsNow }
	picks := func(err error, picked ...string) builtin.PickSensorsFunc {
		return func(_ context.Context, message string, ids []string) ([]string, error) {
			if message != "how charged is it?" || slices.Contains(ids, "load.boiler") || !slices.Contains(ids, "demo-reader.soc") {
				t.Errorf("picked for %q out of %q", message, ids)
			}
			return picked, err
		}
	}
	for name, tc := range map[string]struct {
		shown []string
		pick  builtin.PickSensorsFunc
		want  []string // nil: an error
	}{
		"no list":                    {nil, picks(nil, "demo-reader.soc"), []string{"demo-reader.soc"}},
		"beside the list":            {[]string{"demo-reader.mode"}, picks(nil, "demo-reader.soc"), []string{"demo-reader.mode", "demo-reader.soc"}},
		"a switch":                   {nil, picks(nil, "load.boiler", "demo-reader.soc"), []string{"demo-reader.soc"}},
		"no pick, a list":            {[]string{"demo-reader.mode"}, picks(errors.New("no model")), []string{"demo-reader.mode"}},
		"no pick, no list":           {nil, picks(errors.New("no model")), nil},
		"asks about nothing, a list": {[]string{"demo-reader.mode"}, picks(nil), []string{"demo-reader.mode"}},
		"asks about nothing":         {nil, picks(nil), nil},
	} {
		c := call(builtin.CellsSharedTool, `{}`)
		c.Admin, c.Group, c.Asked = false, forum, "how charged is it?"
		res, err := builtin.NewCellsShared(s, sharedWith(tc.shown...), tc.pick, now).Run(context.Background(), c)
		if (err != nil) != (tc.want == nil) {
			t.Errorf("%s: %+v, %v", name, res, err)
			continue
		}
		var got []struct{ ID string }
		if err == nil {
			if err := json.Unmarshal([]byte(res.Text), &got); err != nil {
				t.Fatal(err)
			}
		}
		var ids []string
		for _, g := range got {
			ids = append(ids, g.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, tc.want) {
			t.Errorf("%s: read %q, want %q", name, ids, tc.want)
		}
	}
}

// Abuse: an admin's words widen nothing outside a group, in a scheduled run or
// in a local-only session.
func TestCellsSharedPicksOnlyInAnAdminsGroupTurn(t *testing.T) {
	clock := cellsNow
	h := builtin.NewCellsShared(sensorCells(t, &clock), sharedWith(), noPick(t), time.Now)
	for name, change := range map[string]func(*tool.Call){
		"a private chat":       func(c *tool.Call) { c.Group = "" },
		"a scheduled run":      func(c *tool.Call) { c.Grant = &tool.Grant{Tools: []string{builtin.CellsSharedTool}} },
		"a local-only session": func(c *tool.Call) { c.LocalOnly = true },
		"another person":       func(c *tool.Call) { c.Asked = "" },
	} {
		c := call(builtin.CellsSharedTool, `{}`)
		c.Group, c.Asked = forum, "everything"
		change(&c)
		if res, err := h.Run(context.Background(), c); !errors.Is(err, tool.ErrForbidden) {
			t.Errorf("%s: %+v, %v", name, res, err)
		}
	}
}

// group.cells asks with the group's title and every sensor, writes the whole
// list, and an empty one takes the sensors away.
func TestGroupCellsSetsTheList(t *testing.T) {
	clock := cellsNow
	f := family()
	r := routingOf(f)
	r.Cells = sensorCells(t, &clock)
	h := handlerOf(t, r.Tools(), "group.cells")
	c := routeCall("group.cells", `{"group":"`+forum+`","cells":["demo-reader.soc","demo-reader.mode","demo-reader.soc"]}`)
	q, err := ask(t, h, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`Family \*one\*`, "demo-reader.mode, demo-reader.soc"} {
		if !strings.Contains(q, want) {
			t.Errorf("the question lacks %q: %q", want, q)
		}
	}
	if _, err := h.Run(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if got := f.groups[0].Cells; !slices.Equal(got, []string{"demo-reader.mode", "demo-reader.soc"}) {
		t.Fatalf("cells %q", got)
	}
	list, err := handlerOf(t, r.Tools(), "destination.list").Run(context.Background(), routeCall("destination.list", `{}`))
	if err != nil || !strings.Contains(list.Text, forum+": demo-reader.mode, demo-reader.soc") {
		t.Fatalf("destination.list does not show them: %v\n%s", err, list.Text)
	}
	if _, err := h.Run(context.Background(), routeCall("group.cells", `{"group":"`+forum+`","cells":[]}`)); err != nil || len(f.groups[0].Cells) != 0 {
		t.Fatalf("cells %q, %v", f.groups[0].Cells, err)
	}
}

// Abuse: only sensors of this node go to a connected group, and never from a
// scheduled run.
func TestGroupCellsRefuses(t *testing.T) {
	clock := cellsNow
	f := family()
	r := routingOf(f)
	r.Cells = sensorCells(t, &clock)
	h := handlerOf(t, r.Tools(), "group.cells")
	for name, args := range map[string]string{
		"a switch":            `{"group":"` + forum + `","cells":["load.boiler"]}`,
		"an unknown cell":     `{"group":"` + forum + `","cells":["no.such"]}`,
		"a topic":             `{"group":"` + k7 + `","cells":["demo-reader.soc"]}`,
		"an unknown group":    `{"group":"telegram:-1002","cells":["demo-reader.soc"]}`,
		"a private chat":      `{"group":"telegram:42","cells":["demo-reader.soc"]}`,
		"an unknown argument": `{"group":"` + forum + `","cells":[],"all":true}`,
	} {
		if _, err := ask(t, h, routeCall("group.cells", args)); err == nil {
			t.Errorf("%s: a question was asked", name)
		}
		if _, err := h.Run(context.Background(), routeCall("group.cells", args)); err == nil {
			t.Errorf("%s was written", name)
		}
	}
	c := routeCall("group.cells", `{"group":"`+forum+`","cells":["demo-reader.soc"]}`)
	c.Grant = &tool.Grant{Tools: []string{"group.cells"}}
	if _, err := h.Run(context.Background(), c); err == nil {
		t.Error("a scheduled run showed a sensor to a group")
	}
	if len(f.groups[0].Cells) != 0 {
		t.Fatalf("cells %q", f.groups[0].Cells)
	}
}

func handlerOf(t *testing.T, hs []tool.Handler, name string) tool.Handler {
	t.Helper()
	i := slices.IndexFunc(hs, func(h tool.Handler) bool { return h.Spec().Name == name })
	if i < 0 {
		t.Fatalf("no tool %s", name)
	}
	return hs[i]
}
