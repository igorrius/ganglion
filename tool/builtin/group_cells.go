package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/igorrius/ganglion/cells"
	"github.com/igorrius/ganglion/settings"
	"github.com/igorrius/ganglion/texts"
	"github.com/igorrius/ganglion/tool"
)

// This file is what a group chat may see of the home (R-DLV-20, ADR-0127):
// cells.shared reads the sensors the admin named for the group, and
// group.cells, the admin's, names them.

// CellsSharedTool is the one tool a group's members get. The agent offers it
// only in a group that has sensors to read.
const CellsSharedTool = "cells.shared"

// GroupCellsFunc is the ids of the sensors a group's members may read, as the
// node's file says now; none for a group that is not connected
// (groups.Connected.Cells).
type GroupCellsFunc func(group string) ([]string, error)

// CellsShared is the cells.shared tool.
type CellsShared struct {
	cells  Cells
	shared GroupCellsFunc
	now    func() time.Time
}

// NewCellsShared returns the cells.shared tool over c, for the groups' lists
// in shared.
func NewCellsShared(c Cells, shared GroupCellsFunc, now func() time.Time) *CellsShared {
	return &CellsShared{cells: c, shared: shared, now: now}
}

// Spec describes cells.shared. It is for everyone in a group, so it takes no
// arguments: which sensors it reads is the admin's list and nothing a
// message can change.
func (*CellsShared) Spec() tool.Spec {
	return tool.Spec{
		Name: CellsSharedTool,
		Description: "Read the home's sensors the owner shows to this group, such as the battery's charge: id, current value and how many " +
			"seconds ago it last changed. Call it whenever someone asks about the home's state, and answer from its result, not from " +
			"earlier messages. A sensor that is not in the answer is not shown to this group, or has no data.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		Class:       tool.ClassRead,
		Policy:      tool.PolicyAuto,
		LocalSafe:   true,
	}
}

// sharedCell is one sensor in the answer of cells.shared.
type sharedCell struct {
	ID    string          `json:"id"`
	Value json.RawMessage `json:"value"`
	AgeS  int64           `json:"age_s"`
}

// Run reads the sensors of the call's group. The group comes from the turn,
// never from the model; outside a group, or in one with no sensors, the call
// is refused. A cell that is on the list and is not a sensor is left out. The
// answer is outside content when a value holds a string (R-RUN-13).
func (t *CellsShared) Run(ctx context.Context, c tool.Call) (tool.Result, error) {
	var ids []string
	if c.Group != "" {
		var err error
		if ids, err = t.shared(c.Group); err != nil {
			return tool.Result{}, fmt.Errorf("%s: %w", CellsSharedTool, err)
		}
	}
	if len(ids) == 0 {
		return tool.Result{}, fmt.Errorf("%s: no sensors are shown in this chat: %w", CellsSharedTool, tool.ErrForbidden)
	}
	all, err := t.cells.List(ctx)
	if err != nil {
		return tool.Result{}, fmt.Errorf("%s: %w", CellsSharedTool, err)
	}
	out := make([]sharedCell, 0, len(ids))
	external := false
	for _, cell := range all {
		if cell.Kind != cells.KindSensor || !slices.Contains(ids, cell.ID) {
			continue
		}
		v := valueOf(cell)
		external = external || outside(cell, v)
		out = append(out, sharedCell{ID: cell.ID, Value: v, AgeS: max(0, int64(t.now().Sub(cell.Updated).Seconds()))})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return tool.Result{}, fmt.Errorf("%s: %w", CellsSharedTool, err)
	}
	return tool.Result{Text: string(b), External: external}, nil
}

type groupCellsArgs struct {
	Group string   `json:"group"`
	Cells []string `json:"cells"`
}

// cellsArgs reads group.cells: a connected group and ids that are sensors
// now, sorted, once each.
func (r Routing) cellsArgs(ctx context.Context, c tool.Call) (settings.Group, []string, error) {
	var a groupCellsArgs
	if err := strictJSON(c.Args, &a); err != nil {
		return settings.Group{}, nil, fmt.Errorf("arguments: %w", err)
	}
	g, err := r.connected(a.Group)
	if err != nil {
		return settings.Group{}, nil, err
	}
	ids := slices.Clone(a.Cells)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > settings.MaxGroupCells {
		return settings.Group{}, nil, fmt.Errorf("a group reads at most %d sensors", settings.MaxGroupCells)
	}
	all, err := r.Cells.List(ctx)
	if err != nil {
		return settings.Group{}, nil, err
	}
	for _, id := range ids {
		if !slices.ContainsFunc(all, func(cell cells.Cell) bool { return cell.ID == id && cell.Kind == cells.KindSensor }) {
			return settings.Group{}, nil, fmt.Errorf("%q is not a sensor of this node; see cells.list", id)
		}
	}
	return g, ids, nil
}

// cellsQuestion names the group and every sensor its members would read.
func (r Routing) cellsQuestion(ctx context.Context, c tool.Call) (tool.Result, error) {
	g, ids, err := r.cellsArgs(ctx, c)
	if err != nil {
		return tool.Result{}, err
	}
	title := texts.Escape(oneLine(g.Name))
	if len(ids) == 0 {
		return tool.Result{Text: c.Speak.Text(texts.AskGroupCellsNone, texts.Vars{varGroupTitle: title})}, nil
	}
	return tool.Result{Text: c.Speak.Text(texts.AskGroupCells,
		texts.Vars{varGroupTitle: title, "cells": texts.Escape(strings.Join(ids, ", "))})}, nil
}

func (r Routing) setCells(ctx context.Context, c tool.Call) (tool.Result, error) {
	g, ids, err := r.cellsArgs(ctx, c)
	if err != nil {
		return tool.Result{}, err
	}
	if err := r.Groups.SetGroupCells(g.Chat, ids); err != nil {
		return tool.Result{}, err
	}
	if len(ids) == 0 {
		return tool.Result{Text: "Done. The group " + r.Key(g.Chat) + " reads no sensors now."}, nil
	}
	return tool.Result{Text: "Done. From the next message in the group " + r.Key(g.Chat) + ", its members can ask about: " +
		strings.Join(ids, ", ") + ". Nothing else has to be set up."}, nil
}

// listCells adds the sensors each connected group may read to
// destination.list.
func (r Routing) listCells(b *strings.Builder) error {
	gs, err := r.Groups.Groups()
	if err != nil {
		return err
	}
	b.WriteString("\nSensors each group's members may ask about (group.cells changes them):\n")
	for _, g := range gs {
		ids := "none"
		if len(g.Cells) > 0 {
			ids = strings.Join(g.Cells, ", ")
		}
		fmt.Fprintf(b, "- %s: %s\n", r.Key(g.Chat), ids)
	}
	return nil
}
