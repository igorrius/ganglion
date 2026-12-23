package config

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/igorrius/ganglion/agent"
	"github.com/igorrius/ganglion/event"
	"github.com/igorrius/ganglion/mcpclient"
	"github.com/igorrius/ganglion/mcpclient/mcpclienttest"
	"github.com/igorrius/ganglion/provider/providertest"
	"github.com/samber/do/v2"
)

// R-DLV-22 and its abuse, over a whole node: members of a group the admin
// opened a server's search to are offered that tool alone, and it runs at once,
// also after its own result tainted the session. A tool that changes something,
// one that asks and one nobody opened stay closed even when the file lists the
// first two; another group has nothing.
func TestAGroupUsesTheToolsOpenedToIt(t *testing.T) {
	const schema = `{"type":"object","properties":{"input":{"type":"string"}}}`
	raws := []json.RawMessage{
		mcpclienttest.Tool("search", "Search the shop.", schema, true),
		mcpclienttest.Tool("receipts", "The account's receipts.", schema, true),
		mcpclienttest.Tool("profile", "The account's profile.", schema, true),
		mcpclienttest.Tool("add_to_cart", "Add to the cart.", schema, false),
	}
	shop := mcpclienttest.NewTLS(t, mcpclienttest.Options{Tools: raws})
	model := providertest.NewServer(t, "sk-test")
	b := modelConfig(t, model)
	file := fmt.Sprintf(`telegram:
  groups:
    - {chat: -1001, name: Family, role: family, tools: [shop.search, shop.profile, shop.add_to_cart]}
    - {chat: -1002, name: Work, role: family}
mcp:
  servers:
    shop:
      url: %s/mcp
      auth: none
      tools: {search: auto, receipts: auto, profile: confirm, add_to_cart: auto}
      fingerprint: %s
`, shop.URL, mcpclient.Fingerprint(raws))
	if err := os.WriteFile(settingsFile(b), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	i := New(ctx, b, slog.New(slog.DiscardHandler))
	do.Override(i, func(do.Injector) (MCPHTTPClient, error) { return MCPHTTPClient{shop.Client()}, nil })
	a, hub := do.MustInvoke[*agent.Agent](i), do.MustInvoke[*mcpclient.Hub](i)
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = hub.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-stopped; _ = i.Shutdown() })
	eventually(t, "the hub to connect", func() bool { return hub.States()[0].State == mcpclient.StateConnected })

	calls := []string{"shop.search", "shop.search", "shop.add_to_cart", "shop.profile", "shop.receipts", "mcp.use"}
	ask := func(n, group string) []providertest.Request {
		t.Helper()
		before := len(model.Requests())
		for _, name := range calls {
			args := `{"input":"milk"}`
			if name == "mcp.use" {
				args = `{"server":"shop","tools":["receipts"]}`
			}
			model.CallTool(name, args)
		}
		model.Reply("done")
		p, _ := json.Marshal(event.Message{Text: "how much is milk?", From: "telegram:user:7", Name: "Olena", Group: group})
		if _, _, err := a.Handle(ctx, event.Event{ID: "01EVTOOLS" + n, IdemKey: "telegram:7003:" + n, Source: "telegram",
			Conv: group + "/45", Kind: event.KindMessage, Payload: p, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		reqs := model.Requests()[before:]
		if len(reqs) != len(calls)+1 {
			t.Fatalf("%d requests", len(reqs))
		}
		return reqs
	}
	answers := func(reqs []providertest.Request) (failed []bool) {
		for _, r := range reqs[1:] {
			text, _ := r.Messages[len(r.Messages)-1]["content"].(string)
			failed = append(failed, strings.HasPrefix(text, "error: "))
		}
		return failed
	}

	open := ask("1", "telegram:-1001")
	if len(open[0].Tools) != 1 || open[0].Tools[0]["function"].(map[string]any)["name"] != "shop.search" {
		t.Fatalf("offered %+v", open[0].Tools)
	}
	if got, want := fmt.Sprint(answers(open)), "[false false true true true true]"; got != want {
		t.Fatalf("refused %s of %v, want %s", got, calls, want)
	}
	if n := shop.Count("tools/call"); n != 2 {
		t.Fatalf("%d calls reached the server, want the two searches", n)
	}
	closed := ask("2", "telegram:-1002")
	if len(closed[0].Tools) != 0 || strings.Contains(fmt.Sprint(answers(closed)), "false") || shop.Count("tools/call") != 2 {
		t.Fatalf("a group nobody opened anything to: offered %+v, refused %v", closed[0].Tools, answers(closed))
	}
}
