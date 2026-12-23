package builtin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/igorrius/ganglion/internal/text"
	"github.com/igorrius/ganglion/settings"
	"github.com/igorrius/ganglion/texts"
	"github.com/igorrius/ganglion/tool"
)

// This file is group.tools, with which the admin opens reading tools of the
// remote MCP servers to a group's members (R-DLV-22, ADR-0129). The tools
// themselves run as they do for the admin; tool.Call.OpensTo says for whom.

// GroupToolsFunc is the names of the remote servers' tools a group's members
// may use, as the node's file says now; none for a group that is not connected
// (groups.Connected.Tools).
type GroupToolsFunc func(group string) ([]string, error)

// maxGroupToolBytes is the most bytes of definitions a group's tools may have:
// each of its turns carries them all, as a session does the ones it turned on
// (R-MCP-4a).
const maxGroupToolBytes = 48 << 10

type groupToolsArgs struct {
	Group string   `json:"group"`
	Tools []string `json:"tools"`
}

// toolsArgs reads group.tools: a connected group and tools that may be opened
// now, sorted, once each.
func (r Routing) toolsArgs(c tool.Call) (settings.Group, []string, error) {
	var a groupToolsArgs
	if err := strictJSON(c.Args, &a); err != nil {
		return settings.Group{}, nil, fmt.Errorf("arguments: %w", err)
	}
	g, err := r.connected(a.Group)
	if err != nil {
		return settings.Group{}, nil, err
	}
	names := slices.Clone(a.Tools)
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) > settings.MaxGroupTools {
		return settings.Group{}, nil, fmt.Errorf("a group uses at most %d tools", settings.MaxGroupTools)
	}
	return g, names, r.canOpen(names)
}

// canOpen refuses a list that names a tool no group may have, naming every
// such tool, and one whose definitions are too big for a turn.
func (r Routing) canOpen(names []string) error {
	var refused []string
	size := 0
	for _, name := range names {
		s, ok := r.Specs(name)
		if !ok || !s.Shareable {
			refused = append(refused, text.Truncate(name, 90))
			continue
		}
		size += len(s.Name) + len(s.Description) + len(s.InputSchema)
	}
	if len(refused) > 0 {
		return fmt.Errorf("these cannot be opened to a group: %s. Only a tool of a server connected now, that the server marks read-only "+
			"and whose policy is auto, can be; mcp.tools lists the names and policies", strings.Join(refused, ", "))
	}
	if size > maxGroupToolBytes {
		return errors.New("the definitions of these tools are too long for every message of a group; name fewer tools")
	}
	return nil
}

// toolsQuestion names the group and every tool its members would use.
func (r Routing) toolsQuestion(_ context.Context, c tool.Call) (tool.Result, error) {
	g, names, err := r.toolsArgs(c)
	if err != nil {
		return tool.Result{}, err
	}
	title := texts.Escape(oneLine(g.Name))
	if len(names) == 0 {
		return tool.Result{Text: c.Speak.Text(texts.AskGroupToolsNone, texts.Vars{varGroupTitle: title})}, nil
	}
	spans := make([]string, len(names))
	for i, name := range names {
		spans[i] = text.CodeSpan(name)
	}
	return tool.Result{Text: c.Speak.Text(texts.AskGroupTools,
		texts.Vars{varGroupTitle: title, "tools": strings.Join(spans, ", ")})}, nil
}

func (r Routing) setTools(_ context.Context, c tool.Call) (tool.Result, error) {
	g, names, err := r.toolsArgs(c)
	if err != nil {
		return tool.Result{}, err
	}
	if err := r.Groups.SetGroupTools(g.Chat, names); err != nil {
		return tool.Result{}, err
	}
	if len(names) == 0 {
		return tool.Result{Text: "Done. The group " + r.Key(g.Chat) + " uses no remote tools now."}, nil
	}
	return tool.Result{Text: "Done. From the next message in the group " + r.Key(g.Chat) + ", its members can use: " +
		strings.Join(names, ", ") + ". Nothing else has to be set up."}, nil
}

// listTools writes the remote servers' tools each group may use.
func listTools(b *strings.Builder, gs []settings.Group, key GroupKeyFunc) {
	b.WriteString("\nRemote servers' tools each group's members may use (group.tools changes them):\n")
	for _, g := range gs {
		names := "none"
		if len(g.Tools) > 0 {
			names = strings.Join(g.Tools, ", ")
		}
		fmt.Fprintf(b, "- %s: %s\n", key(g.Chat), names)
	}
}
