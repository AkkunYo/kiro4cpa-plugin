package kiro

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"image/png"
	"sync"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

const (
	// Kiro enforces its field limit on the encoded string.
	maxImageChars  = 400000
	maxSourceChars = 8 << 20
	maxImagePixels = 12_000_000
)

// The plugin shares CPA's process. Only one attachment may hold decoded
// pixels and encoding buffers at a time. Header-only estimates never wait.
var imageResizeMu sync.Mutex

// Work on accepted attachments after tool pairing, before any network retries.
// Reuse results within this request only, including repeated history images.
func (s *conversationState) resizeImages() {
	cache := make(map[kiroImage]kiroImage)
	remaining := 2 * maxImagePixels
	process := func(images []kiroImage) {
		for i, img := range images {
			data := img.Source.Bytes
			if img.Format == "gif" || len(data) > maxSourceChars {
				continue
			}
			if previous, ok := cache[img]; ok {
				images[i] = previous
				continue
			}
			if len(cache) >= 8 {
				continue
			}
			cfg, err := imageHeader("image/"+img.Format, data)
			long := max(cfg.Width, cfg.Height)
			if err != nil || cfg.Width < 1 || cfg.Height < 1 || long > 8192 || (long <= imageLongSide && len(data) <= maxImageChars) {
				continue
			}
			pixels := cfg.Width * cfg.Height
			if pixels > min(remaining, maxImagePixels) {
				continue
			}
			remaining -= pixels
			images[i] = shrinkImage(img)
			cache[img] = images[i]
		}
	}
	process(s.CurrentMessage.UserInputMessage.Images)
	for _, h := range s.History {
		if h.UserInputMessage != nil {
			process(h.UserInputMessage.Images)
		}
	}
}

// Preserve unsupported formats, animation, transparency and orientation
// metadata. Invalid or incomplete source images are left for Kiro to handle.
func shrinkImage(original kiroImage) kiroImage {
	imageResizeMu.Lock()
	defer imageResizeMu.Unlock()
	raw, err := base64.StdEncoding.DecodeString(original.Source.Bytes)
	if err != nil {
		return original
	}
	r := bytes.NewReader(raw)
	var src image.Image
	switch original.Format {
	case "jpeg":
		if bytes.Contains(raw, []byte("Exif\x00\x00")) {
			return original
		}
		src, err = jpeg.Decode(r)
	case "png":
		if bytes.Contains(raw, []byte("acTL")) || bytes.Contains(raw, []byte("eXIf")) {
			return original
		}
		src, err = png.Decode(r)
	case "webp":
		if bytes.Contains(raw, []byte("ANIM")) || bytes.Contains(raw, []byte("EXIF")) {
			return original
		}
		src, err = webp.Decode(r)
	default:
		return original
	}
	if err != nil {
		return original
	}
	if opaque, ok := src.(interface{ Opaque() bool }); !ok || !opaque.Opaque() {
		return original
	}

	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	long := max(w, h)
	var encoded bytes.Buffer
	for edge := min(imageLongSide, long); ; edge = edge * 3 / 4 {
		frame := src
		if edge < long {
			width := max(1, (w*edge+long/2)/long)
			height := max(1, (h*edge+long/2)/long)
			scaled := image.NewRGBA(image.Rect(0, 0, width, height))
			draw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), src, src.Bounds(), draw.Src, nil)
			frame = scaled
		}
		for _, quality := range []int{85, 65, 45, 35} {
			encoded.Reset()
			if jpeg.Encode(&encoded, frame, &jpeg.Options{Quality: quality}) != nil {
				return original
			}
			size := base64.StdEncoding.EncodedLen(encoded.Len())
			if size <= maxImageChars && size < len(original.Source.Bytes) {
				out := kiroImage{Format: "jpeg"}
				out.Source.Bytes = base64.StdEncoding.EncodeToString(encoded.Bytes())
				return out
			}
		}
		if edge <= 256 || len(original.Source.Bytes) <= maxImageChars {
			return original
		}
	}
}
