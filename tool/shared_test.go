package tool_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/igorrius/ganglion/tool"
)

// A tool the admin opened to a group is listed and runs for that group's
// members without being turned on; for anybody else, in a scheduled run, or
// when it is not Shareable, it stays the admin's (R-DLV-22).
func TestSharedTools(t *testing.T) {
	search, buy := onDemand("shop.search", true), onDemand("shop.buy", true)
	search.spec.Shareable = true
	r, err := tool.NewRegistry(local{}, search, buy)
	if err != nil {
		t.Fatal(err)
	}
	both := []string{"shop.search", "shop.buy", "gone.tool"}
	if got := specNames(r.SharedSpecs(both)); !slices.Equal(got, []string{"shop.search"}) {
		t.Fatalf("SharedSpecs = %v", got)
	}
	if got := r.SharedSpecs(nil); got != nil {
		t.Fatalf("SharedSpecs of nothing = %v", got)
	}
	member := tool.Call{Name: "shop.search", Group: "g", Shared: both}
	if res, err := r.Run(context.Background(), member); err != nil || res.Text != "ran shop.search" {
		t.Fatalf("a member's call = %q, %v", res.Text, err)
	}
	for name, change := range map[string]func(*tool.Call){
		"not shareable":   func(c *tool.Call) { c.Name = "shop.buy" },
		"not opened":      func(c *tool.Call) { c.Shared = []string{"shop.buy"} },
		"outside a group": func(c *tool.Call) { c.Group = "" },
		"a scheduled run": func(c *tool.Call) { c.Grant = &tool.Grant{Tools: both} },
	} {
		c := member
		change(&c)
		if _, err := r.Run(context.Background(), c); !errors.Is(err, tool.ErrForbidden) {
			t.Errorf("%s: %v, want ErrForbidden", name, err)
		}
	}
}
