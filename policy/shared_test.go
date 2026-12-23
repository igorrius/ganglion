package policy_test

import (
	"testing"

	"github.com/igorrius/ganglion/policy"
	"github.com/igorrius/ganglion/tool"
)

// R-DLV-22: a tool opened to a group runs there at once, tainted session or
// not, and never asks, since nobody in a group may answer; every other rule
// that refuses still does.
func TestDecideAToolOpenedToAGroup(t *testing.T) {
	search := spec("shop.search", tool.ClassExternal, tool.PolicyAuto)
	search.Shareable, search.AskTaintedInput = true, true
	member := tool.Call{Conv: "g/45", Principal: "p", Group: "g", Shared: []string{"shop.search"}, Tainted: true, Args: args("input", "milk")}
	for name, tc := range map[string]struct {
		spec func(*tool.Spec)
		call func(*tool.Call)
		want tool.Policy
	}{
		"opened":          {nil, nil, tool.PolicyAuto},
		"not opened":      {nil, func(c *tool.Call) { c.Shared = nil }, tool.PolicyForbidden},
		"outside a group": {nil, func(c *tool.Call) { c.Group = "" }, tool.PolicyForbidden},
		"local-only":      {nil, func(c *tool.Call) { c.LocalOnly = true }, tool.PolicyForbidden},
		"too deep":        {nil, func(c *tool.Call) { c.Depth = 4 }, tool.PolicyForbidden},
		"a scheduled run": {nil, func(c *tool.Call) { c.Grant = &tool.Grant{Tools: []string{"shop.search"}} }, tool.PolicyForbidden},
		"not shareable":   {func(s *tool.Spec) { s.Shareable = false }, nil, tool.PolicyForbidden},
		"it asks":         {func(s *tool.Spec) { s.Policy = tool.PolicyConfirm }, nil, tool.PolicyForbidden},
		"an admin's private chat keeps its rules": {nil, func(c *tool.Call) { c.Admin, c.Group = true, "" }, tool.PolicyConfirm},
	} {
		s, c := search, member
		if tc.spec != nil {
			tc.spec(&s)
		}
		if tc.call != nil {
			tc.call(&c)
		}
		if got, _ := policy.Decide(policy.DefaultConfig(), s, c); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}
