package vision_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/igorrius/ganglion/vision"
)

func picture(t *testing.T, w, h int, enc func(*bytes.Buffer, image.Image) error) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		img.Set(x, x%h, color.RGBA{R: 200, A: 255})
	}
	var b bytes.Buffer
	if err := enc(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngOf(b *bytes.Buffer, i image.Image) error  { return png.Encode(b, i) }
func jpegOf(b *bytes.Buffer, i image.Image) error { return jpeg.Encode(b, i, nil) }
func gifOf(b *bytes.Buffer, i image.Image) error  { return gif.Encode(b, i, nil) }

// webpHeader is a minimal lossless WebP header that claims w×h.
func webpHeader(w, h int) []byte {
	bits := uint32(w-1) | uint32(h-1)<<14
	vp8l := append([]byte{0x2f}, binary.LittleEndian.AppendUint32(nil, bits)...)
	chunk := append([]byte("VP8L"), binary.LittleEndian.AppendUint32(nil, uint32(len(vp8l)))...)
	chunk = append(chunk, vp8l...)
	out := append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(4+len(chunk)))...)
	return append(append(out, "WEBP"...), chunk...)
}

func TestInspectKnowsTheFormatsBySignature(t *testing.T) {
	for name, c := range map[string]struct {
		b    []byte
		want vision.Format
	}{
		"png":  {picture(t, 30, 20, pngOf), vision.FormatPNG},
		"jpeg": {picture(t, 30, 20, jpegOf), vision.FormatJPEG},
		"gif":  {picture(t, 30, 20, gifOf), vision.FormatGIF},
		"webp": {webpHeader(30, 20), vision.FormatWebP},
	} {
		p, err := vision.Inspect(c.b)
		if err != nil || p != (vision.Picture{Format: c.want, Width: 30, Height: 20}) {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
	}
}

// The bytes decide, not a name or a claimed type: text, a PDF, or a
// signature with a broken header are no picture.
func TestInspectRefusesWhatIsNoPicture(t *testing.T) {
	for name, b := range map[string][]byte{
		"text":           []byte("just a text file pretending to be meter.jpg"),
		"pdf":            []byte("%PDF-1.7\n..."),
		"empty":          nil,
		"jpeg signature": []byte("\xff\xd8\xff garbage"),
		"png signature":  []byte("\x89PNG\r\n\x1a\n garbage"),
	} {
		if _, err := vision.Inspect(b); !errors.Is(err, vision.ErrNotPicture) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// A small file that claims huge dimensions is refused from its header,
// before anything is decoded (a decompression bomb).
func TestInspectRefusesADecompressionBomb(t *testing.T) {
	head := pngHeader(50_000, 50_000) // 2.5 gigapixels in a few dozen bytes
	if _, err := vision.Inspect(head); !errors.Is(err, vision.ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
	if _, err := vision.Prepare(head); !errors.Is(err, vision.ErrTooLarge) {
		t.Fatalf("Prepare err = %v", err)
	}
	if _, err := vision.Inspect(webpHeader(16_000, 16_000)); !errors.Is(err, vision.ErrTooLarge) {
		t.Fatalf("webp err = %v", err)
	}
}

// pngHeader is a PNG signature and an IHDR chunk that claims w×h.
func pngHeader(w, h uint32) []byte {
	data := append([]byte("IHDR"), binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, w), h)...)
	data = append(data, 8, 2, 0, 0, 0)
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(data)-4))
	chunk = append(chunk, data...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(data))
	return append([]byte("\x89PNG\r\n\x1a\n"), chunk...)
}

func TestPrepareKeepsAPictureWithinTheLimits(t *testing.T) {
	b := picture(t, 640, 480, pngOf)
	img, err := vision.Prepare(b)
	if err != nil || img.MIME != "image/png" || !bytes.Equal(img.Data, b) {
		t.Fatalf("%s %d bytes, %v", img.MIME, len(img.Data), err)
	}
}

func TestPrepareScalesALargePictureDown(t *testing.T) {
	img, err := vision.Prepare(picture(t, 4000, 1000, pngOf))
	if err != nil || img.MIME != "image/jpeg" {
		t.Fatalf("%s, %v", img.MIME, err)
	}
	p, err := vision.Inspect(img.Data)
	if err != nil || p.Width != 2048 || p.Height != 512 {
		t.Fatalf("scaled to %+v, %v", p, err)
	}
}
