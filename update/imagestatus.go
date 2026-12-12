package update

import (
	"context"
	"strings"

	"github.com/igorrius/ganglion/status"
	"github.com/igorrius/ganglion/texts"
)

// ImageSource is the /status source that says when the node's image lags: it
// is older than the release the node runs, or lacks a program the node needs
// (R-UPD-10). It reads what the node already knows and asks nobody.
type ImageSource struct{ U *Updater }

// Name implements status.Source.
func (ImageSource) Name() string { return "image-lag" }

// Status implements status.Source: nothing for a node that does not know its
// image or whose image is current and complete; else a warning per fact,
// naming the image to move to.
func (s ImageSource) Status(context.Context, status.Scope) ([]status.Check, error) {
	version, behind, lacks := s.U.ImageState()
	running, err := Running(s.U.running)
	if err != nil || (!behind && len(lacks) == 0) {
		return nil, nil //nolint:nilerr // a build without a release version has no image to compare
	}
	vars := texts.Vars{varImage: texts.Escape(version), "running": texts.Escape(running.String()), "ref": ImageRef(running)}
	var out []status.Check
	if behind {
		line := texts.StatusImageBehind
		if version == "" {
			line = texts.StatusImageBehindUnknown
		}
		out = append(out, status.Check{Section: status.SectionProblems, State: status.Warn, Line: line, Vars: vars})
	}
	if len(lacks) > 0 {
		vars["lacks"] = LacksText(lacks)
		out = append(out, status.Check{Section: status.SectionProblems, State: status.Warn, Line: texts.StatusImageLacks, Vars: vars})
	}
	return out, nil
}

// LacksText lists the programs lacks with what each is for, as
// "pdftotext (reading PDFs), pdftoppm (looking at PDF pages)", ready to
// go into a message as a value.
func LacksText(lacks []Lack) string {
	parts := make([]string, len(lacks))
	for i, l := range lacks {
		parts[i] = texts.Escape(l.Program) + " (" + texts.Escape(l.For) + ")"
	}
	return strings.Join(parts, ", ")
}
