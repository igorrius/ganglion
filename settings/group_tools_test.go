package settings_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/igorrius/ganglion/settings"
)

// R-DLV-22: a group's tools are written to its line and survive a new Allow; a
// bad list or an unknown group changes nothing. Removing a server takes its
// tools, and only its, off every group, so a server connected later under the
// same name opens nothing by itself.
func TestGroupToolsAreWrittenAndGoWithTheServer(t *testing.T) {
	p := writeFile(t, "telegram:\n  groups:\n    - chat: -1001 # ours\n      name: A\n      role: family\n    - {chat: -1002, role: family, tools: [shop.search]}\n")
	f, m := settings.TelegramFile{Path: p}, settings.MCPFile{Path: p}
	if err := m.SetServer("shop", shop()); err != nil {
		t.Fatal(err)
	}
	if err := f.SetGroupTools(-1001, []string{"shop.order", "shop.search", "shop2.search"}); err != nil {
		t.Fatal(err)
	}
	if err := f.SetGroup(settings.Group{Chat: -1001, Name: "B", Role: settings.GroupRoleFamily}); err != nil {
		t.Fatal(err)
	}
	before := read(t, p)
	for name, err := range map[string]error{
		"no server":     f.SetGroupTools(-1001, []string{"search"}),
		"twice":         f.SetGroupTools(-1001, []string{"a.b", "a.b"}),
		"too many":      f.SetGroupTools(-1001, make([]string, settings.MaxGroupTools+1)),
		"not connected": f.SetGroupTools(-1003, []string{"shop.search"}),
	} {
		if err == nil {
			t.Errorf("%s was written", name)
		}
	}
	if read(t, p) != before || !strings.Contains(before, "# ours") {
		t.Fatalf("a refused list changed the file, or a comment was lost:\n%s", read(t, p))
	}
	if err := m.RemoveServer("shop"); err != nil {
		t.Fatal(err)
	}
	gs := loaded(t, p).Telegram.Groups
	if !slices.Equal(gs[0].Tools, []string{"shop2.search"}) || len(gs[1].Tools) != 0 {
		t.Fatalf("after the server left: %+v", gs)
	}
	if err := f.SetGroupTools(-1001, nil); err != nil || strings.Contains(read(t, p), "tools") {
		t.Fatalf("an empty list left the key (%v):\n%s", err, read(t, p))
	}
}
