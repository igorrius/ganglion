package update

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/igorrius/ganglion/status"
	"github.com/igorrius/ganglion/texts"
)

// imageUpdater is an Updater that runs running in an image of imageVersion
// that misses lacks.
func imageUpdater(t *testing.T, running, imageVersion string, image bool, lacks ...Lack) *Updater {
	t.Helper()
	u, _, _ := updaterKit(t, running)
	WithImage(image)(u)
	WithImageVersion(imageVersion)(u)
	WithLacks(func() []Lack { return lacks })(u)
	return u
}

func TestUpdaterStatusSaysWhenTheImageLags(t *testing.T) {
	pdf := Lack{Program: "pdftotext", For: "reading PDFs"}
	for name, c := range map[string]struct {
		running, image string
		known          bool
		lacks          []Lack
		behind         bool
	}{
		"image older than the release":      {"v0.3.0", "v0.2.1", true, nil, true},
		"image of the release":              {"v0.3.0", "v0.3.0", true, nil, false},
		"image newer than the release":      {"v0.3.0", "v0.4.0", true, nil, false},
		"image after the release's tag":     {"v0.3.0", "v0.3.0-2-gabc1234", true, nil, false},
		"unknown image under a release":     {"v0.3.0", "", true, nil, true},
		"image without a release version":   {"v0.3.0", "dev", true, nil, false},
		"a program is missing":              {"v0.3.0", "v0.3.0", true, []Lack{pdf}, false},
		"no image known: nothing is said":   {"v0.3.0", "", false, []Lack{pdf}, false},
		"a build without a release version": {"v0.3.0-2-gabc", "", true, nil, false},
		"older image and a missing program": {"v0.3.0", "v0.2.1", true, []Lack{pdf}, true},
	} {
		t.Run(name, func(t *testing.T) {
			st, err := imageUpdater(t, c.running, c.image, c.known, c.lacks...).Status(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			wantVersion, wantLacks := c.image, len(c.lacks)
			if !c.known {
				wantVersion, wantLacks = "", 0
			}
			if st.ImageBehind != c.behind || st.ImageVersion != wantVersion || len(st.Lacks) != wantLacks {
				t.Fatalf("%+v", st)
			}
		})
	}
}

func TestImageSource(t *testing.T) {
	pdf := Lack{Program: "pdftotext", For: "reading PDFs"}
	for name, c := range map[string]struct {
		u    *Updater
		want []texts.Key
	}{
		"current and complete":    {imageUpdater(t, "v0.3.0", "v0.3.0", true), nil},
		"no image known":          {imageUpdater(t, "v0.3.0", "", false, pdf), nil},
		"a build without version": {imageUpdater(t, "dev", "", true), nil},
		"older image":             {imageUpdater(t, "v0.3.0", "v0.2.1", true), []texts.Key{texts.StatusImageBehind}},
		"unknown image":           {imageUpdater(t, "v0.3.0", "", true), []texts.Key{texts.StatusImageBehindUnknown}},
		"a program is missing":    {imageUpdater(t, "v0.3.0", "v0.3.0", true, pdf), []texts.Key{texts.StatusImageLacks}},
		"both": {imageUpdater(t, "v0.3.0", "v0.2.1", true, pdf),
			[]texts.Key{texts.StatusImageBehind, texts.StatusImageLacks}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ImageSource{U: c.u}.Status(context.Background(), status.Scope{})
			if err != nil || len(got) != len(c.want) {
				t.Fatalf("%+v %v", got, err)
			}
			for i, ch := range got {
				if ch.Line != c.want[i] || ch.State != status.Warn || ch.Section != status.SectionProblems {
					t.Fatalf("line %d: %+v", i, ch)
				}
				if ch.Vars["ref"] != "ghcr.io/igorrius/ganglion:0.3.0" {
					t.Fatalf("vars %v", ch.Vars)
				}
			}
		})
	}
	got, _ := ImageSource{U: imageUpdater(t, "v0.3.0", "v0.2.1", true, pdf)}.Status(context.Background(), status.Scope{})
	if got[0].Vars["image"] != "v0.2.1" || got[0].Vars["running"] != "v0.3.0" || got[1].Vars["lacks"] != "pdftotext (reading PDFs)" {
		t.Fatalf("vars %v %v", got[0].Vars, got[1].Vars)
	}
}

func TestEnvRefusalNamesTheImage(t *testing.T) {
	v, _ := ParseVersion("v0.9.0")
	err := EnvError{Version: v, Need: 3, Image: 2}
	if !errors.Is(err, ErrEnv) || RefusalKey(err) != texts.UpdateRefusedEnv {
		t.Fatalf("%v", err)
	}
	if got := RefusalVars(err)["image"]; got != "ghcr.io/igorrius/ganglion:0.9.0" {
		t.Fatalf("image %q", got)
	}
	if got := RefusalVars(ErrEnv)["image"]; got != Image || strings.Contains(got, ":") {
		t.Fatalf("a refusal without a version names %q", got)
	}
	if RefusalVars(ErrNotNewer) != nil {
		t.Fatal("another refusal has values")
	}
}

func TestStoreRefusalForTheImageCarriesTheRelease(t *testing.T) {
	k := newKit(t, WithImageEnv(2))
	k.opts.env = 3
	_, err := k.install("v0.3.0", "v0.2.1")
	var env EnvError
	if !errors.As(err, &env) || env.Version.String() != "v0.3.0" || env.Need != 3 || env.Image != 2 {
		t.Fatalf("%v", err)
	}
	if got := RefusalVars(err)["image"]; got != "ghcr.io/igorrius/ganglion:0.3.0" {
		t.Fatalf("image %q", got)
	}
}
