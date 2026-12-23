package agent

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/igorrius/ganglion/event"
	"github.com/igorrius/ganglion/internal/urlnorm"
	"github.com/igorrius/ganglion/mcpclient"
	"github.com/igorrius/ganglion/provider"
	"github.com/igorrius/ganglion/tool"
	"github.com/igorrius/ganglion/tool/builtin"
	"github.com/igorrius/ganglion/turns"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// AdminFunc reports whether a principal is an admin: only admins get
// tools (design section 4, rule 8), but for cells.shared and the tools opened to a group
// (R-DLV-20, R-DLV-22). An error leaves the turn to be handled again; it never counts as "not an admin".
type AdminFunc func(ctx context.Context, principal string) (bool, error)

// maxPlanCalls is the ceiling of plan calls in a turn: they do not spend
// MaxSteps, since ticks would use it all (ADR-0052), but they are not free.
const maxPlanCalls = 32

// errPlanLimit refuses a plan call past maxPlanCalls. The real work may have
// budget left, so it does not tell the model to stop, as errCallLimit does.
var errPlanLimit = errors.New("no more plan updates in this turn; go on with the work")

// maxOnDemandCalls is the ceiling of mcp.tools and mcp.use calls in a turn:
// they spend neither MaxSteps nor an API step (ADR-0100), but they are not
// free. It is as high as the tools a session may have on (mcpclient.MaxOn).
const maxOnDemandCalls = 16

// errOnDemandLimit refuses an mcp.tools or mcp.use call past maxOnDemandCalls.
// The work itself has its budget, so it tells the model to go on with it.
var errOnDemandLimit = errors.New("no more tool listing or turning on in this turn; go on with the work using the tools you have")

// errCallLimit refuses a CLI provider's tool call once the turn's
// budget, MaxSteps calls, is spent (ADR-0036); the model reads it.
var errCallLimit = errors.New("tool call limit for this turn reached; answer with what you have")

// proposeTool is the tool that ends the first-run introduction.
const proposeTool = "persona.propose"

// searchTool is the tool whose results make URLs known (design section 4,
// rule 2).
const searchTool = "web.search"

// traced puts every tool call in a span. Nothing from the arguments or
// the result goes into it.
func (a *Agent) traced(next tool.Func) tool.Func {
	return func(ctx context.Context, c tool.Call) (tool.Result, error) {
		ctx, span := a.in.tracer.Start(ctx, "tool.call", trace.WithAttributes(attribute.String("tool", c.Name)))
		defer span.End()
		result, err := next(ctx, c)
		span.SetAttributes(attribute.Bool("ok", err == nil))
		return result, err
	}
}

// toolSpecs are the tools the model is offered in this turn, in the
// provider's shape; a scheduled task is offered only its grant's tools
// (the policy refuses the others anyway), an expiry's turn none (ruling
// R33), and the persona tool is offered
// only where the introduction rules are (a session with outside content
// is not asked for a persona; the tool refuses it anyway).
func (a *Agent) toolSpecs(t *turn) []provider.Tool {
	if t.noTools {
		return nil
	}
	return a.offer(t, slices.Concat(a.d.Tools.Specs(t.admin), a.d.Tools.SharedSpecs(a.sharedTools(t))))
}

// sharedTools are the remote servers' tools the admin opened to the turn's
// group (R-DLV-22); none outside a group. A list that cannot be read opens
// nothing.
func (a *Agent) sharedTools(t *turn) []string {
	if t.msg.Group == "" {
		return nil
	}
	names, err := a.d.GroupTools(t.msg.Group)
	if err != nil {
		a.log.Warn("agent: a group's tools not read", "conv", t.event.Conv, "err", err)
		return nil
	}
	return names
}

// onDemandSpecs are the on-demand tools the session has on at the start of
// this step, in the provider's shape, under the same rules as toolSpecs
// (R-MCP-4a). Only this part of the list changes from step to step.
func (a *Agent) onDemandSpecs(t *turn) []provider.Tool {
	if t.noTools {
		return nil
	}
	return a.offer(t, a.d.Tools.OnDemandSpecs(t.admin, t.on))
}

// offer is specs in the provider's shape, without what the turn must not
// be offered: the persona tool outside the introduction, cells.shared
// outside a group that has sensors to read, and in a scheduled task anything
// outside its grant.
func (a *Agent) offer(t *turn, specs []tool.Spec) []provider.Tool {
	out := make([]provider.Tool, 0, len(specs))
	for _, s := range specs {
		if s.Name == proposeTool && !a.introducing(t) {
			continue
		}
		if s.Name == builtin.CellsSharedTool && !a.sharesCells(t) {
			continue
		}
		if t.grant == nil || slices.Contains(t.grant.Tools, s.Name) {
			out = append(out, provider.Tool{Name: s.Name, Description: s.Description, InputSchema: s.InputSchema})
		}
	}
	return out
}

// sharesCells reports whether the turn's group may read any sensor
// (R-DLV-20), or an admin asks there, who may read what they ask about
// (R-DLV-21). A list that cannot be read offers nothing.
func (a *Agent) sharesCells(t *turn) bool {
	if t.msg.Group == "" {
		return false
	}
	if t.asked() != "" {
		return true
	}
	ids, err := a.d.GroupCells(t.msg.Group)
	if err != nil {
		a.log.Warn("agent: a group's sensors not read", "conv", t.event.Conv, "err", err)
		return false
	}
	return len(ids) > 0
}

// introducing reports whether the turn gets the introduction rules: an
// admin's session that holds no outside content, outside a scheduled
// task, while the persona tool is on offer, which the registry lists only
// until persona/ has a *.md file.
func (a *Agent) introducing(t *turn) bool {
	return t.admin && !t.state.Tainted && t.grant == nil && a.d.Tools.Offered(proposeTool, true)
}

// runTools runs the model's tool calls in order and returns their results
// as tool messages; a failed call's result is its error text. No call starts
// while an addition waits (R-LIVE-2): this one and the rest get a result
// saying so, are not numbered and are not journalled. run is how many ran,
// from the first.
func (a *Agent) runTools(ctx context.Context, t *turn, calls []provider.ToolCall) (out []provider.Message, run int) {
	out = make([]provider.Message, 0, len(calls))
	for i, call := range calls {
		if len(a.behind(ctx, t)) > 0 {
			for _, skipped := range calls[i:] {
				out = append(out, provider.Message{Role: provider.RoleTool, ToolCallID: skipped.ID, Content: skippedResult})
			}
			a.in.skippedCalls.Add(ctx, int64(len(calls)-i))
			return out, i
		}
		out = append(out, a.runTool(ctx, t, call))
	}
	return out, len(calls)
}

// runTool runs one call of an API model's tool_calls and returns its
// result as a tool message; a failed call's result is its error text.
func (a *Agent) runTool(ctx context.Context, t *turn, call provider.ToolCall) provider.Message {
	text, err := a.useTool(ctx, t, call, false)
	if err != nil {
		text = "error: " + err.Error()
	}
	return provider.Message{Role: provider.RoleTool, ToolCallID: call.ID, Content: text}
}

// exec is the turn's provider.Exec for a provider that runs its own tool
// loop (the claude CLI over the MCP bridge, R-PRV-6): every call takes
// the same path as an API model's, through useTool, and the turn's CLI
// calls are capped at MaxSteps, the API loop's limit (ADR-0036). Each
// call that ran is logged for the history as an API model's call would
// be (takeExecLog).
func (a *Agent) exec(t *turn) provider.Exec {
	return func(ctx context.Context, call provider.ToolCall) (string, error) {
		return a.useTool(ctx, t, call, true)
	}
}

// toolsNow is the turn's provider.ToolsFunc for a provider that runs its
// own tool loop: base, and the on-demand tools the session has on now,
// under onDemandSpecs' rules. Such a run is one step of the turn, but its
// model takes a step after every call, so a tool mcp.use turned on is
// callable from the CLI's next step (R-MCP-4a): handing the list out
// moves t.on with it, and the registry runs exactly what is offered.
func (a *Agent) toolsNow(t *turn, base []provider.Tool) provider.ToolsFunc {
	return func() []provider.Tool {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.on = slices.Clone(t.state.Tools)
		return slices.Concat(base, a.onDemandSpecs(t))
	}
}

// logExec keeps a CLI provider's call and its result for the history, in
// the API path's form: an assistant message with the call and the tool
// message that answers it. The call has no id over MCP, so it gets one
// from the turn and its number, unique in the session. The caller holds
// t.mu.
func (t *turn) logExec(call provider.ToolCall, text string, err error) {
	call.ID = "cli_" + strings.ToLower(t.event.ID) + "_" + strconv.Itoa(t.calls)
	if err != nil {
		text = "error: " + err.Error()
	}
	t.execLog = append(t.execLog,
		provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{call}},
		provider.Message{Role: provider.RoleTool, ToolCallID: call.ID, Content: text})
}

// takeExecLog returns the calls a CLI provider ran since the last take,
// for the history, and forgets them.
func (t *turn) takeExecLog() []provider.Message {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := t.execLog
	t.execLog = nil
	return out
}

// toolCalls is the number of calls the turn has run; a callCount.
func (t *turn) toolCalls() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

// useTool runs one call and applies its result to the turn: it numbers
// the call, runs it through the chain, marks an external result as data
// and taints the session, keeps the tool's outgoing messages for the
// turn, whether the call failed or not, and remembers a call parked for
// confirmation in the state. It returns the text the model reads.
//
// It holds the turn's lock for the whole call: a CLI provider may call
// in parallel, and a later call must see the taint an earlier external
// result set (ADR-0036), with the call numbers continuing the
// turn's count. A capped call (a CLI provider's) past the turn's budget
// is refused with errCallLimit before it is numbered, run or journalled, and
// so is one that an addition overtook, which also ends the run with
// errAdditionWaiting (R-LIVE-2). A call that finished with an addition waiting
// returns its real result and ends the run (R-LIVE-3).
func (a *Agent) useTool(ctx context.Context, t *turn, call provider.ToolCall, capped bool) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if capped {
		if err := a.heldBack(ctx, t); err != nil {
			return "", err
		}
	}
	if err := t.spend(call, capped, a.cfg.MaxSteps); err != nil {
		return "", err
	}
	t.calls++
	text, err := a.applyTool(ctx, t, call)
	if capped {
		t.logExec(call, text, err)
		a.endRunIfWaiting(ctx, t)
	}
	return text, err
}

// spend counts the call against the turn's budget, or refuses it: a plan call
// against its own ceiling, on both routes (errPlanLimit); a CLI provider's other
// calls against MaxSteps (errCallLimit). An on-demand call (mcp.tools,
// mcp.use) has its own ceiling too and spends no step (errOnDemandLimit). The caller holds t.mu.
func (t *turn) spend(call provider.ToolCall, capped bool, maxSteps int) error {
	switch {
	case isOnDemandCall(call):
		if t.onDemandCalls >= maxOnDemandCalls {
			return errOnDemandLimit
		}
		t.onDemandCalls++
	case isPlanCall(call):
		if t.planCalls >= maxPlanCalls {
			return errPlanLimit
		}
		t.planCalls++
	case capped:
		if t.execCalls >= maxSteps {
			return errCallLimit
		}
		t.execCalls++
	}
	return nil
}

// isOnDemandCall is the bookkeeping of on-demand tools: mcp.tools and mcp.use.
func isOnDemandCall(call provider.ToolCall) bool {
	return call.Name == mcpclient.ToolsTool || call.Name == mcpclient.UseTool
}

func isPlanCall(call provider.ToolCall) bool {
	return call.Name == builtin.PlanShowTool || call.Name == builtin.PlanStepTool
}

// applyTool runs the turn's numbered call through the chain and applies
// its result to the turn (useTool). The caller holds t.mu.
func (a *Agent) applyTool(ctx context.Context, t *turn, call provider.ToolCall) (string, error) {
	started := time.Now()
	if !isPlanCall(call) {
		a.report(t, t.refs[0], event.StageTool)
	}
	result, err := a.tool(ctx, a.toolCall(ctx, t, call))
	// A failed call can still carry messages, such as the alert about
	// a call outside a task's grant.
	t.out = append(t.out, result.Out...)
	use := turns.ToolUse{Name: call.Name, OK: err == nil, Ms: time.Since(started).Milliseconds()}
	if result.Pending != "" {
		use.Note = turns.NoteAsked
	}
	t.record.Tools = append(t.record.Tools, use)
	if err != nil {
		return "", err
	}
	text := result.Text
	if result.External {
		t.state.Tainted = true
		text = tool.WrapExternal(call.Name, result.Text)
	}
	if call.Name == searchTool {
		t.known.add(result.Text)
	}
	if result.Pending != "" && !slices.Contains(t.state.Pending, result.Pending) {
		t.state.Pending = append(t.state.Pending, result.Pending)
	}
	if result.Pending != "" && a.replaceOlder(ctx, t, result.Pending) {
		text += textReplaced
	}
	if result.Job != "" && !slices.Contains(t.state.Commands, result.Job) {
		t.state.Commands = append(t.state.Commands, result.Job)
	}
	t.state.Tools = addNew(t.state.Tools, result.On)
	return text, nil
}

// addNew is list with the names of add that it does not hold yet.
func addNew(list, add []string) []string {
	for _, name := range add {
		if !slices.Contains(list, name) {
			list = append(slices.Clone(list), name)
		}
	}
	return list
}

// textReplaced is added to what the model reads when a new question
// replaced an earlier waiting one of the same tool (ADR-0088).
const textReplaced = " It replaced the earlier waiting question of the same tool, which the owner can no longer press."

// replaceOlder withdraws the waiting questions of the same tool that the new
// pending call id replaces: it drops them from the session's pending list and
// folds their messages. It reports whether any was replaced. A failure is
// logged and leaves the old questions to expire.
func (a *Agent) replaceOlder(ctx context.Context, t *turn, id string) bool {
	items, err := a.d.Pending.Replace(ctx, id)
	if err != nil {
		a.log.Warn("agent: older questions not replaced", "pending", id, "err", err)
		return false
	}
	for _, it := range items {
		t.state.Pending = slices.DeleteFunc(slices.Clone(t.state.Pending), func(p string) bool { return p == it.ID })
		a.closeReplaced(ctx, t, it)
	}
	return len(items) > 0
}

// toolCall is the context of the turn's next call.
func (a *Agent) toolCall(ctx context.Context, t *turn, call provider.ToolCall) tool.Call {
	return tool.Call{
		TurnID: t.event.ID, N: t.calls, Conv: t.event.Conv, Transport: t.transport, Group: t.msg.Group, Principal: t.msg.From, Asked: t.asked(), Shared: a.sharedTools(t),
		Admin: t.admin, Tainted: t.state.Tainted, LocalOnly: t.state.LocalOnly, Grant: t.grant, KnownURL: t.known.has, Depth: t.depth,
		Speak: a.speaker(ctx, t), On: t.on, TurnedOn: t.state.Tools, Name: call.Name, Args: call.Args, Planned: a.planned(ctx, t.event.Conv),
	}
}

// planned asks the conversation's approved plan, at the time of the call, so a
// plan shown earlier in the same turn counts and a closed one does not. A
// command matches argv exact and in the same folder, "" read as home on both
// sides. A plan that cannot be read approves nothing.
func (a *Agent) planned(ctx context.Context, conv string) tool.CommandFunc {
	return func(cmd tool.Command) bool {
		list, err := a.d.Plans.Approved(ctx, conv)
		if err != nil {
			a.log.Warn("agent: approved plan not read", "conv", conv, "err", err)
			return false
		}
		return slices.ContainsFunc(list, func(p tool.Command) bool { return p.SameAs(cmd, a.cfg.Home) })
	}
}

// urlSet is the normalised addresses a turn may fetch without asking: the
// ones in the user's messages and in earlier web.search results.
type urlSet map[string]struct{}

// add puts the addresses of text in the set.
func (s urlSet) add(text string) {
	for _, raw := range urlnorm.Find(text) {
		if u, ok := urlnorm.Normalize(raw); ok {
			s[u] = struct{}{}
		}
	}
}

// has reports whether raw, normalised, is in the set.
func (s urlSet) has(raw string) bool {
	u, ok := urlnorm.Normalize(raw)
	if !ok {
		return false
	}
	_, known := s[u]
	return known
}

// knownURLs collects the set from a session's history: the person's
// messages and the results of web.search calls, paired with their calls
// by id. A note (confirmation, button, command) is not the person's
// words and does not count, nor does outside text in a message (a forward, a quote).
func knownURLs(msgs []provider.Message) urlSet {
	set := urlSet{}
	searches := map[string]bool{} // ids of web.search calls
	for _, m := range msgs {
		switch m.Role {
		case provider.RoleUser:
			if !isNote(m.Content) {
				set.add(tool.StripExternal(m.Content))
			}
		case provider.RoleAssistant:
			for _, c := range m.ToolCalls {
				searches[c.ID] = c.Name == searchTool
			}
		case provider.RoleTool:
			if searches[m.ToolCallID] {
				set.add(m.Content)
			}
		case provider.RoleSystem:
		}
	}
	return set
}

// isNote reports whether a user-role message is a note the agent wrote
// into the history, not the person's words.
func isNote(content string) bool {
	for _, p := range []string{confirmationPrefix, buttonPrefix, commandPrefix} {
		if strings.HasPrefix(content, p) {
			return true
		}
	}
	return false
}

// allOnDemand reports whether every call is an on-demand one.
func allOnDemand(calls []provider.ToolCall) bool {
	return slices.IndexFunc(calls, func(c provider.ToolCall) bool { return !isOnDemandCall(c) }) < 0
}

// onDemand is the number of on-demand calls the turn has made.
func (t *turn) onDemand() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.onDemandCalls
}
