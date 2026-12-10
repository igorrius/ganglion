package vision

import (
	"bytes"
	"errors"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"

	"github.com/igorrius/ganglion/provider"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// Format is a picture format the node sends to a vision model.
type Format string

// Formats, by the MIME type a model is told.
const (
	FormatJPEG Format = "image/jpeg"
	FormatPNG  Format = "image/png"
	FormatWebP Format = "image/webp"
	FormatGIF  Format = "image/gif"
)

const (
	// MaxPixels is the largest picture looked at, read from its header
	// before anything is decoded: a small file that claims huge dimensions
	// is refused before it can take the node's memory (ADR-0120).
	MaxPixels = 40_000_000
	// maxSide and maxBytes are what a picture may be and still go to the
	// provider as it is: the strictest common limits of the OpenAI-
	// compatible APIs and the models behind them. A larger one is scaled
	// down to maxSide on its long side and sent as JPEG.
	maxSide  = 2048
	maxBytes = 5 << 20
	// jpegQuality is the quality of a scaled picture.
	jpegQuality = 85
)

// Errors of Inspect and Prepare. The tool turns them into fixed texts.
var (
	// ErrNotPicture means the bytes are not JPEG, PNG, WebP or GIF, or
	// their header cannot be read: the signature decides, never the
	// sender's name or type.
	ErrNotPicture = errors.New("vision: not a JPEG, PNG, WebP or GIF picture")
	// ErrTooLarge means the picture is over MaxPixels.
	ErrTooLarge = errors.New("vision: the picture is too large")
)

// Picture is what a picture's header says.
type Picture struct {
	Format        Format
	Width, Height int
}

// format is one known format: how its bytes start and how its header and
// its pixels are read. Only these decoders run: no format registered by
// another package is ever tried on outside bytes.
type format struct {
	f      Format
	match  func(b []byte) bool
	config func(r *bytes.Reader) (image.Config, error)
	decode func(r *bytes.Reader) (image.Image, error)
}

var formats = []format{
	{FormatJPEG, prefix("\xff\xd8\xff"), func(r *bytes.Reader) (image.Config, error) { return jpeg.DecodeConfig(r) },
		func(r *bytes.Reader) (image.Image, error) { return jpeg.Decode(r) }},
	{FormatPNG, prefix("\x89PNG\r\n\x1a\n"), func(r *bytes.Reader) (image.Config, error) { return png.DecodeConfig(r) },
		func(r *bytes.Reader) (image.Image, error) { return png.Decode(r) }},
	{FormatGIF, func(b []byte) bool { return prefix("GIF87a")(b) || prefix("GIF89a")(b) },
		func(r *bytes.Reader) (image.Config, error) { return gif.DecodeConfig(r) },
		func(r *bytes.Reader) (image.Image, error) { return gif.Decode(r) }},
	{FormatWebP, func(b []byte) bool { return len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" },
		func(r *bytes.Reader) (image.Config, error) { return webp.DecodeConfig(r) },
		func(r *bytes.Reader) (image.Image, error) { return webp.Decode(r) }},
}

func prefix(p string) func([]byte) bool {
	return func(b []byte) bool { return bytes.HasPrefix(b, []byte(p)) }
}

// detect returns the format whose signature b starts with.
func detect(b []byte) (format, bool) {
	for _, f := range formats {
		if f.match(b) {
			return f, true
		}
	}
	return format{}, false
}

// Inspect decides from the bytes whether they are a picture the node looks
// at, and reads its dimensions from the header without decoding it. It
// returns ErrNotPicture or ErrTooLarge.
func Inspect(b []byte) (Picture, error) {
	f, ok := detect(b)
	if !ok {
		return Picture{}, ErrNotPicture
	}
	c, err := f.config(bytes.NewReader(b))
	if err != nil || c.Width <= 0 || c.Height <= 0 {
		return Picture{}, ErrNotPicture
	}
	if int64(c.Width)*int64(c.Height) > MaxPixels {
		return Picture{}, ErrTooLarge
	}
	return Picture{Format: f.f, Width: c.Width, Height: c.Height}, nil
}

// Prepare returns the picture as it goes to the model: the bytes as they
// are when within the provider's limits, otherwise decoded, scaled down to
// maxSide on its long side and encoded as JPEG. b must have passed
// Inspect, which bounds the decode. A GIF gives its first frame.
func Prepare(b []byte) (provider.Image, error) {
	p, err := Inspect(b)
	if err != nil {
		return provider.Image{}, err
	}
	if max(p.Width, p.Height) <= maxSide && len(b) <= maxBytes {
		return provider.Image{MIME: string(p.Format), Data: b}, nil
	}
	f, _ := detect(b)
	src, err := f.decode(bytes.NewReader(b))
	if err != nil {
		return provider.Image{}, ErrNotPicture
	}
	w, h := scaled(p.Width, p.Height)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return provider.Image{}, err
	}
	return provider.Image{MIME: string(FormatJPEG), Data: out.Bytes()}, nil
}

// scaled is w×h fitted into maxSide on the long side, keeping the aspect
// and at least one pixel on each side. A picture within it keeps its size:
// it was too heavy, not too big, and JPEG makes it lighter.
func scaled(w, h int) (int, int) {
	long := max(w, h)
	if long <= maxSide {
		return w, h
	}
	return max(1, w*maxSide/long), max(1, h*maxSide/long)
}
