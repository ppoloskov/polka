// JPEG XL cover support. Recent Flibusta dumps store covers in covers/ as
// JXL, which browsers barely render (Chrome/Edge dropped support, Firefox is
// behind a flag), so we decode it on the server and re-encode to JPEG. The
// gen2brain/jpegxl decoder runs on wazero (pure Go, no CGO) under the
// "nodynamic" build tag, so cross-compilation to every target is preserved.
package library

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"

	"github.com/gen2brain/jpegxl"
)

// MaxCoverPixels bounds the decoded dimensions of a JXL image to prevent OOM
// bombs when transcoding covers or illustrations to JPEG.
const MaxCoverPixels = 25_000_000

// IsJXL recognizes JPEG XL by signature: a bare codestream (FF 0A) or the
// ISO-BMFF container (0x0C "JXL \r\n\x87\n").
func IsJXL(d []byte) bool {
	if len(d) >= 2 && d[0] == 0xFF && d[1] == 0x0A {
		return true
	}
	return len(d) >= 12 && bytes.Equal(d[:12],
		[]byte{0x00, 0x00, 0x00, 0x0C, 'J', 'X', 'L', ' ', 0x0D, 0x0A, 0x87, 0x0A})
}

// DecodeJXLToJPEG decodes JXL (enforcing maxPixels before decoding) and
// composites it onto an opaque white background before encoding as JPEG.
func DecodeJXLToJPEG(d []byte, maxPixels int) ([]byte, error) {
	if maxPixels <= 0 {
		maxPixels = MaxCoverPixels
	}
	cfg, err := jpegxl.DecodeConfig(bytes.NewReader(d))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > int64(maxPixels) {
		return nil, fmt.Errorf("jxl dimensions %dx%d exceed limit %d pixels", cfg.Width, cfg.Height, maxPixels)
	}
	img, err := jpegxl.Decode(bytes.NewReader(d))
	if err != nil {
		return nil, err
	}
	bounds := img.Bounds()
	rgba := image.NewRGBA(bounds)
	draw.Draw(rgba, bounds, image.White, image.Point{}, draw.Src)
	draw.Draw(rgba, bounds, img, bounds.Min, draw.Over)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, rgba, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// normalizeCover converts a cover into something browsers understand: JXL is
// re-encoded to JPEG, everything else is returned as is. The result is cached
// higher up the stack (Library.covers), so the transcode happens once.
func normalizeCover(data []byte, mime string) ([]byte, string, error) {
	if IsJXL(data) {
		out, err := DecodeJXLToJPEG(data, MaxCoverPixels)
		if err != nil {
			return nil, "", err
		}
		return out, "image/jpeg", nil
	}
	return data, mime, nil
}
