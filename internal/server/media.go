package server

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"

	"github.com/vestigiumincaligne/polka/internal/library"
)

// allowedRasterMimes are the ONLY MIME types served inline as images.
// Serving untrusted HTML, JS, or SVG inline on Polka's origin would bypass
// CSP script-src 'self' and enable stored XSS.
var allowedRasterMimes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/gif":  true,
	"image/webp": true,
}

// serveSafeImage is the single chokepoint for serving book covers and reader
// illustrations. It sniffs actual bytes (ignoring untrusted XML/OPF MIME
// attributes), normalizes JXL to JPEG with pixel-count caps and white-alpha
// compositing, enforces ETag/304 + private caching, and blocks active content.
func serveSafeImage(w http.ResponseWriter, r *http.Request, data []byte, cacheControl string) {
	if len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	if library.IsJXL(data) {
		jpeg, err := library.DecodeJXLToJPEG(data, library.MaxCoverPixels)
		if err != nil {
			http.Error(w, "unsupported image", http.StatusUnsupportedMediaType)
			return
		}
		data = jpeg
	}
	detected := http.DetectContentType(data)
	if !allowedRasterMimes[detected] {
		// Never serve HTML, JS, SVG, or arbitrary payloads inline on Polka's origin.
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment")
		w.Header().Set("Cache-Control", "private, no-store")
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", cacheControl)
	if r != nil && r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", detected)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}
