// Package builder turns a module's source in the workspace into the two files
// the module store installs, its code and its manifest (R-RUN-9, ADR-0061).
// A Rust build runs in the command sandbox on a temporary copy of the source
// and leaves nothing behind; a JavaScript module's code is its source, which
// is checked and never run (R-RUN-21, ADR-0130).
package builder

import (
	"context"
	"errors"
)

// Language is what a module is written in.
type Language string

// The languages a source folder may be in. Rust and JavaScript are built
// (ADR-0063, ADR-0130): the others are detected and refused with
// ErrNoBuilder.
const (
	Rust   Language = "rust"
	JS     Language = "js"
	Go     Language = "go"
	TinyGo Language = "tinygo"
)

// Abilities are the languages this node can build, each with its toolchain's
// version line.
type Abilities map[Language]string

// Source is a module's source folder in the workspace.
type Source struct {
	Name string // short name, e.g. "demo-reader"
	Dir  string // the folder in the workspace
	// Progress is told how many crates the build has compiled so far, as
	// cargo prints its "Compiling" lines, for the job's card (R-LIVE-9); nil
	// tells nobody. It is called from the build's output copying, so it must
	// not block.
	Progress ProgressFunc
}

// ProgressFunc is told the count of crates compiled so far.
type ProgressFunc func(crates int)

// report tells p the count n; a nil p is told nothing.
func (p ProgressFunc) report(n int) {
	if p != nil {
		p(n)
	}
}

// Artifact is what a build made.
type Artifact struct {
	Code     []byte // the .wasm, or a JavaScript module's main.js
	Manifest []byte // the source folder's manifest.yaml
	Language Language
	// SHA256 is the build's identity, the digest modstore.Digest makes over
	// both files: the sha256 of the sha256 of the code followed by the sha256
	// of the manifest, in hex.
	SHA256 string
}

// Log is the end of the build's output, stdout and stderr together, for the
// agent. It is the build tool's text and the source's: outside content.
type Log string

// Builder builds modules.
type Builder interface {
	// Can says which languages this node builds, with their toolchains.
	Can(ctx context.Context) (Abilities, error)
	// Build builds src. The log comes back with a failed build too.
	Build(ctx context.Context, src Source) (Artifact, Log, error)
}

// ErrNoBuilder is a source in a language this node has no toolchain or no
// builder for.
var ErrNoBuilder = errors.New("builder: no builder for this language on this node")
