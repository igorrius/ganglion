package config

import (
	"context"
	"log/slog"
	"slices"
	"testing"

	"github.com/igorrius/ganglion/tool"
	"github.com/igorrius/ganglion/tool/builtin"
	"github.com/samber/do/v2"
)

func TestWebToolsFollowTheSettings(t *testing.T) {
	for _, tc := range []struct {
		name      string
		key       string
		off       bool
		hasSearch bool
		backend   string // the search backend Read picks; "" for none
	}{
		{"without a key, the key is looked for in the store at each search", "", false, true, searchStoredKey},
		{"Brave with a key read at start", "BSA-key", false, true, searchBrave},
		{"search off", "BSA-key", true, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := agentConfig(t)
			b.Agent.BraveKey, b.Agent.SearchOff = tc.key, tc.off
			i := New(context.Background(), b, slog.New(slog.DiscardHandler))
			t.Cleanup(func() { _ = i.Shutdown() })
			reg, err := do.Invoke[*tool.Registry](i)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := reg.Spec("web.fetch"); !ok {
				t.Error("web.fetch is not registered")
			}
			if _, ok := reg.Spec("web.search"); ok != tc.hasSearch {
				t.Errorf("web.search registered = %v, want %v", ok, tc.hasSearch)
			}
			var picked []string
			for _, d := range i.ListInvokedServices() {
				if slices.Contains([]string{searchBrave, searchStoredKey}, d.Service) {
					picked = append(picked, d.Service)
				}
			}
			if want := slices.DeleteFunc([]string{tc.backend}, func(s string) bool { return s == "" }); !slices.Equal(picked, want) {
				t.Errorf("search backends made = %v, want %v", picked, want)
			}
		})
	}
}

// onlyCellsShared reports whether cells.shared, which the agent offers only in
// a group the admin showed sensors to (R-DLV-20), is all there is.
func onlyCellsShared(specs []tool.Spec) bool {
	return len(specs) == 1 && specs[0].Name == builtin.CellsSharedTool
}

// Every tool but cells.shared is for admins only (design section 4, rule 8): a
// spec without AdminOnly would be offered to everyone.
func TestEveryToolIsAdminOnly(t *testing.T) {
	i := New(context.Background(), agentConfig(t), slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = i.Shutdown() })
	reg, err := do.Invoke[*tool.Registry](i)
	if err != nil {
		t.Fatal(err)
	}
	if specs := reg.Specs(false); !onlyCellsShared(specs) {
		t.Fatalf("tools offered to non-admins: %+v", specs)
	}
	if len(reg.Specs(true)) == 0 {
		t.Fatal("no tools at all")
	}
}

// Every tool declares its parameters, so tool.CheckArgs can hold the
// model to them (ruling R18).
func TestEveryToolDeclaresItsParameters(t *testing.T) {
	i := New(context.Background(), agentConfig(t), slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = i.Shutdown() })
	reg, err := do.Invoke[*tool.Registry](i)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range reg.Specs(true) {
		if _, err := tool.Properties(s); err != nil {
			t.Errorf("%s declares no properties: %s", s.Name, s.InputSchema)
		}
	}
}

// ADR-0049: what may run in a local-only session is a deliberate list. A new
// tool is refused there until it is added here on purpose.
func TestLocalSafeToolsAreTheListed(t *testing.T) {
	i := New(context.Background(), agentConfig(t), slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = i.Shutdown() })
	reg, err := do.Invoke[*tool.Registry](i)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range reg.Specs(true) {
		if s.LocalSafe {
			got = append(got, s.Name)
		}
		if s.Name == "web.fetch" || s.Name == "web.search" || s.Name == "memory.write" || s.Name == "message.send" || s.Name == "schedule.create" ||
			s.Name == "host.exec" {
			if s.LocalSafe {
				t.Errorf("%s leaves the node", s.Name)
			}
		}
	}
	slices.Sort(got)
	want := []string{"cells.get", "cells.list", "cells.shared", "host.stats", "journal.search", "language.set", "logs.search", "memory.read", "memory.recall", "schedule.list", "skill.read", "turns.failed"}
	if !slices.Equal(got, want) {
		t.Fatalf("local-safe tools %v, want %v", got, want)
	}
}
