package builder

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"

	"github.com/igorrius/ganglion/runner"
)

const (
	// jsFile is the one source file of a JavaScript module.
	jsFile = "main.js"
	// maxJS is the largest main.js a build takes.
	maxJS = 256 << 10
	// jsEngine is what Can answers for JavaScript: the engine is in the
	// binary, so there is no toolchain to ask.
	jsEngine = "QuickJS"
)

// jsImport is an import or a re-export at the start of a line. It is for the
// words of the refusal alone: an import written so that it is missed here
// finds no file when the module is checked or runs.
var jsImport = regexp.MustCompile(`(?m)^[ \t]*(?:import\s*["']|(?:import|export)\b[^;"'()=]*\bfrom\s*["'])`)

// IsJS reports whether a module with this manifest.yaml is built as
// JavaScript: such a build runs no tool and has no dependencies.
func IsJS(manifest []byte) bool { return runner.LanguageOf(manifest) == runner.LanguageJS }

// buildJS makes the artifact of a JavaScript module: main.js as it is, once it
// parses. Nothing of it runs, so nothing is copied or confined.
func (l *Local) buildJS(ctx context.Context, src Source, manifest []byte) (Artifact, error) {
	code, err := readRegular(filepath.Join(src.Dir, jsFile), maxJS)
	if errors.Is(err, fs.ErrNotExist) {
		return Artifact{}, fmt.Errorf("builder: %s has no %s: a JavaScript module is that one file and %s", src.Name, jsFile, manifestFile)
	}
	if err != nil {
		return Artifact{}, fmt.Errorf("builder: %s: %w", src.Name, err)
	}
	if jsImport.Match(code) {
		return Artifact{}, fmt.Errorf("builder: %s: %s imports another file: a JavaScript module is one file, with no imports and no packages", src.Name, jsFile)
	}
	if err := runner.CheckJS(ctx, src.Name, code); err != nil {
		return Artifact{}, fmt.Errorf("builder: checking %s: %w", src.Name, err)
	}
	return Artifact{Code: code, Manifest: manifest, Language: JS, SHA256: digest(code, manifest)}, nil
}
