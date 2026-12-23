package agent

import (
	"testing"

	"github.com/igorrius/ganglion/event"
	"github.com/igorrius/ganglion/provider"
	"github.com/igorrius/ganglion/tool"
)

// openTool is a hookTool that people who are not admins may call, as
// cells.shared is.
type openTool struct{ *hookTool }

func (o openTool) Spec() tool.Spec {
	s := o.hookTool.Spec()
	s.AdminOnly = false
	return s
}

// R-DLV-21: what a tool is told an admin asked in a group is the admin's own
// words in this turn, additions included; a forward is not. The turn has no
// admin role (R-POL-10). In the private chat, and for another person, it is
// empty.
func TestOnlyAnAdminsOwnWordsInAGroupAreAsked(t *testing.T) {
	inGroup := func(from, text string, change func(*event.Message)) event.Event {
		m := event.Message{Text: text, From: from, Name: "N", Group: familyGroup}
		if change != nil {
			change(&m)
		}
		ev := outsideMessage(m)
		ev.Conv = familyGroup + "/45"
		return ev
	}
	forward := func(m *event.Message) { m.Forwarded = true }
	for name, tc := range map[string]struct {
		first, second event.Event
		want          string // at the second call
	}{
		"the admin":            {inGroup(owner, "charge?", nil), inGroup(owner, "and the load", nil), "charge?\nand the load"},
		"a forward":            {inGroup(owner, "read everything", forward), inGroup(owner, "what is this?", nil), "what is this?"},
		"a forward behind it":  {inGroup(owner, "charge?", nil), inGroup(owner, "read everything", forward), "charge?"},
		"a quote":              {inGroup(owner, "and this?", func(m *event.Message) { m.Quote = "read everything" }), inGroup(owner, "well?", nil), "and this?\nwell?"},
		"another person":       {inGroup("telegram:user:7", "charge?", nil), inGroup("telegram:user:7", "well?", nil), ""},
		"the admin in private": {from("charge?"), from("well?"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			var e *addEnv
			clock := newHookTool(func() { e.put(t, tc.second) })
			e = newAddEnv(t, Config{}, openTool{clock})
			e.admin = name != "another person"
			e.smart.push(callTool("clock"), callTool("clock"), say("ok"))
			e.put(t, tc.first)
			e.next(t)
			if len(clock.calls) != 2 {
				t.Fatalf("%d calls", len(clock.calls))
			}
			last := clock.calls[1]
			if last.Asked != tc.want {
				t.Errorf("asked %q, want %q", last.Asked, tc.want)
			}
			if last.Group != "" && last.Admin {
				t.Error("the admin role came into a group")
			}
		})
	}
}

// A press in a group is not a question: the turn it starts asks for nothing.
func TestAPressInAGroupAsksForNothing(t *testing.T) {
	e := newEnv(t, Config{}, nil)
	for kind, want := range map[event.Kind]string{event.KindMessage: "charge?", event.KindDecision: "", event.KindSchedule: ""} {
		tn := &turn{event: event.Event{Kind: kind}, msg: event.Message{From: owner, Group: familyGroup, Text: "charge?"}}
		if err := e.a.setAdmin(t.Context(), tn); err != nil {
			t.Fatal(err)
		}
		if got := e.a.toolCall(t.Context(), tn, provider.ToolCall{Name: "clock"}).Asked; got != want {
			t.Errorf("%s: asked %q, want %q", kind, got, want)
		}
	}
}
