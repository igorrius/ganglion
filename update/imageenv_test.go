package update

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// imageLevels is what each level of update/image-env added to the image's
// runtime stage in apt packages (ADR-0124). A release that adds a package a
// release relies on raises the level and adds its row.
var imageLevels = []struct {
	level int
	added []string
}{
	{1, []string{"git", "ca-certificates", "curl", "build-essential"}},
	{2, []string{"poppler-utils"}},
}

// runtimePackages are the packages the last stage of a Dockerfile installs
// with `apt-get install -y --no-install-recommends`.
func runtimePackages(dockerfile string) ([]string, error) {
	i := strings.LastIndex(dockerfile, "\nFROM ")
	if i < 0 {
		return nil, fmt.Errorf("no runtime stage")
	}
	const install = "apt-get install -y --no-install-recommends"
	stage := strings.ReplaceAll(dockerfile[i:], "\\\n", " ")
	_, rest, ok := strings.Cut(stage, install)
	if !ok {
		return nil, fmt.Errorf("no %q in the runtime stage", install)
	}
	line, _, _ := strings.Cut(rest, "\n")
	var pkgs []string
	for w := range strings.FieldsSeq(line) {
		if w == "&&" {
			break
		}
		pkgs = append(pkgs, w)
	}
	return pkgs, nil
}

// imagePackagesAt are the packages the image has at level, from the table;
// ok is false for a level the table has no row for.
func imagePackagesAt(level int) (pkgs []string, ok bool) {
	for _, l := range imageLevels {
		pkgs = append(pkgs, l.added...)
		if l.level == level {
			return pkgs, true
		}
	}
	return nil, false
}

// checkImageLevel is why the Dockerfile's packages and the level are out of
// step, "" when they agree.
func checkImageLevel(dockerfile string, level int) string {
	const fix = "the image's packages changed: raise update/image-env and add the level here"
	have, err := runtimePackages(dockerfile)
	if err != nil {
		return err.Error()
	}
	want, ok := imagePackagesAt(level)
	if !ok {
		return fmt.Sprintf("%s (level %d has no row)", fix, level)
	}
	slices.Sort(have)
	slices.Sort(want)
	if !slices.Equal(have, want) {
		return fmt.Sprintf("%s: the Dockerfile installs %v, level %d has %v", fix, have, level, want)
	}
	return ""
}

func TestImageEnvMatchesTheDockerfilePackages(t *testing.T) {
	dockerfile, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	level, err := os.ReadFile("image-env")
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(level)))
	if err != nil {
		t.Fatal(err)
	}
	if why := checkImageLevel(string(dockerfile), n); why != "" {
		t.Fatal(why)
	}
}

func TestCheckImageLevel(t *testing.T) {
	file := func(pkgs string) string {
		return "FROM golang AS build\nRUN apt-get install -y --no-install-recommends gcc\n\n" +
			"FROM debian\nRUN apt-get update \\\n && apt-get install -y --no-install-recommends " + pkgs + " \\\n && rm -rf /var/lib\n"
	}
	const l1, l2 = "git ca-certificates curl build-essential", "git ca-certificates curl build-essential poppler-utils"
	for name, c := range map[string]struct {
		pkgs  string
		level int
		ok    bool
	}{
		"level 1":                   {l1, 1, true},
		"level 2, any order":        {"poppler-utils curl git build-essential ca-certificates", 2, true},
		"a package without a level": {l2, 1, false},
		"a level without a package": {l1, 2, false},
		"a new package":             {l2 + " ffmpeg", 2, false},
		"a level with no row":       {l2, 3, false},
	} {
		why := checkImageLevel(file(c.pkgs), c.level)
		if (why == "") != c.ok || (!c.ok && !strings.Contains(why, "raise update/image-env and add the level here")) {
			t.Errorf("%s: %q", name, why)
		}
	}
	if why := checkImageLevel("FROM debian\n", 1); why == "" {
		t.Error("a Dockerfile without the install passes")
	}
}
