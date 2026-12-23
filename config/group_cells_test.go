package config

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/igorrius/ganglion/agent"
	"github.com/igorrius/ganglion/cells"
	"github.com/igorrius/ganglion/event"
	"github.com/igorrius/ganglion/provider/providertest"
	"github.com/samber/do/v2"
)

// R-DLV-20: in a group the admin showed a sensor to, anyone may ask about it:
// the model is offered cells.shared alone and gets that sensor's value. In a
// connected group with no sensors, and for a model that calls the tool anyway,
// there is nothing.
func TestAGroupReadsTheSensorsShownToIt(t *testing.T) {
	model := providertest.NewServer(t, "sk-test")
	b := modelConfig(t, model)
	file := "telegram:\n  groups:\n    - {chat: -1001, name: Family, role: family, cells: [demo-reader.soc]}\n    - {chat: -1002, name: Work, role: family}\n"
	if err := os.WriteFile(settingsFile(b), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	i := New(context.Background(), b, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = i.Shutdown() })
	ctx := context.Background()
	cs := do.MustInvoke[*cells.Service](i)
	for id, v := range map[string]string{"demo-reader.soc": "78", "demo-reader.secret": "4242"} {
		if err := cs.DefineOwned(ctx, cells.OwnedDef{ID: id, Owner: "local/demo-reader", Kind: cells.KindSensor}); err != nil {
			t.Fatal(err)
		}
		if _, err := cs.Report(ctx, id, json.RawMessage(v), cells.CauseExternal, "module:demo-reader"); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(n, group string) []providertest.Request {
		t.Helper()
		before := len(model.Requests())
		model.CallTool("cells.shared", `{}`)
		model.Reply("done")
		p, _ := json.Marshal(event.Message{Text: "what is the charge?", From: "telegram:user:7", Name: "Olena", Group: group})
		if _, _, err := do.MustInvoke[*agent.Agent](i).Handle(ctx, event.Event{ID: "01EVGROUP" + n, IdemKey: "telegram:7001:" + n, Source: "telegram",
			Conv: group + "/45", Kind: event.KindMessage, Payload: p, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		reqs := model.Requests()[before:]
		if len(reqs) != 2 {
			t.Fatalf("%d requests", len(reqs))
		}
		return reqs
	}
	seen := func(reqs []providertest.Request) string {
		text, _ := reqs[1].Messages[len(reqs[1].Messages)-1]["content"].(string)
		return text
	}

	shown := ask("1", "telegram:-1001")
	if len(shown[0].Tools) != 1 || shown[0].Tools[0]["function"].(map[string]any)["name"] != "cells.shared" {
		t.Fatalf("offered %+v", shown[0].Tools)
	}
	if got := seen(shown); !strings.Contains(got, `"demo-reader.soc","value":78`) || strings.Contains(got, "4242") {
		t.Fatalf("the model saw %q", got)
	}
	hidden := ask("2", "telegram:-1002")
	if got := seen(hidden); len(hidden[0].Tools) != 0 || strings.Contains(got, "78") || !strings.Contains(got, "error") {
		t.Fatalf("offered %+v, the model saw %q", hidden[0].Tools, got)
	}
}
