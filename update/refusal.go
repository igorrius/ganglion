package update

import (
	"errors"
	"fmt"

	"github.com/igorrius/ganglion/texts"
)

// Image is the project's published image, without a tag; a node that runs a
// build without a release version moves to Image:<version without v> once.
const Image = "ghcr.io/igorrius/ganglion"

// ImageRef is the image that holds the release v: Image, a colon and the
// version without its v.
func ImageRef(v Version) string {
	return Image + ":" + v.String()[1:]
}

// varImage is the name of the value that holds an image in a text.
const varImage = "image"

// EnvError is the refusal of a release that needs a newer image: Version is
// the release, so the reply can name the image that carries its level. It
// is ErrEnv.
type EnvError struct {
	Version     Version
	Need, Image int // the level the release needs and the level of the image
}

// Error implements error.
func (e EnvError) Error() string {
	return fmt.Sprintf("%s: needs level %d, the image has %d", ErrEnv, e.Need, e.Image)
}

// Unwrap makes the error an ErrEnv.
func (e EnvError) Unwrap() error { return ErrEnv }

// RefusalVars are the values of the text RefusalKey names: the image to move
// to for a release that needs a newer image, the project's image for the
// same refusal without a version, nothing for the rest.
func RefusalVars(err error) texts.Vars {
	var env EnvError
	switch {
	case errors.As(err, &env) && !env.Version.IsZero():
		return texts.Vars{varImage: ImageRef(env.Version)}
	case errors.Is(err, ErrEnv):
		return texts.Vars{varImage: Image}
	}
	return nil
}

// refusalTexts are the sentinels an update is refused with, in the order they
// are tried, each with its own words (R-UPD-2…5). Nothing in an error's own
// string is ever shown: it may hold what the network said.
var refusalTexts = []struct {
	err error
	key texts.Key
}{
	{ErrBadVersion, texts.UpdateRefusedBadVersion},
	{ErrNotNewer, texts.UpdateRefusedNotNewer},
	{ErrNotFound, texts.UpdateRefusedNotFound},
	{ErrNoPlatform, texts.UpdateRefusedNoPlatform},
	{ErrIncomplete, texts.UpdateRefusedIncomplete},
	{ErrBadSignature, texts.UpdateRefusedSignature},
	{ErrBadSums, texts.UpdateRefusedSums},
	{ErrSumMismatch, texts.UpdateRefusedMismatch},
	{ErrBadManifest, texts.UpdateRefusedManifest},
	{ErrEnv, texts.UpdateRefusedEnv},
	{ErrBusy, texts.UpdateRefusedBusy},
	{ErrFetch, texts.UpdateRefusedFetch},
	{ErrNoPrevious, texts.UpdateRefusedNoPrevious},
	{ErrBadState, texts.UpdateRefusedState},
}

// RefusalKey is the text that says why err refused an update or a
// rollback; an error that is none of the sentinels is the general one.
func RefusalKey(err error) texts.Key {
	for _, r := range refusalTexts {
		if errors.Is(err, r.err) {
			return r.key
		}
	}
	return texts.UpdateRefusedOther
}
