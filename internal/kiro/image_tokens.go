package kiro

import (
	"encoding/base64"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"golang.org/x/image/webp"
)

const imageLongSide = 1568

// Only inspect actual image blocks, never arbitrary data inside tool arguments.
// Keep the existing text estimate (including JSON framing) and round it once.
func estimateContentTokens(raw []byte) int {
	if len(raw) == 0 || raw[0] != '[' {
		return estimateTokens(string(raw))
	}
	var text tokenEstimate
	offset, images := 0, 0
	addImage := func(block ojson.Result) {
		data := block.Get("source.data").Str
		if data == "" {
			return
		}
		text.add(string(raw[offset:block.Index]))
		offset = block.Index + len(block.Raw)
		images += estimateImageTokens(block.Get("source.media_type").Str, data)
	}
	for block := range ojson.GetBytesNoCopy(raw, "@this").Values() {
		switch block.Get("type").Str {
		case "image":
			addImage(block)
		case "tool_result":
			content := block.Get("content")
			if content.IsArray() {
				for item := range content.Values() {
					if item.Get("type").Str == "image" {
						addImage(item)
					}
				}
			}
		}
	}
	text.add(string(raw[offset:]))
	return text.tokens() + images
}

// Reading dimensions must never require decoding an entire attachment or
// allocating a pixel buffer. Bound the encoded input too (e.g. many newlines).
func imageHeader(mediaType, data string) (image.Config, error) {
	const headerBytes = 64 << 10
	encoded := io.LimitReader(strings.NewReader(data), int64(base64.StdEncoding.EncodedLen(headerBytes)))
	r := io.LimitReader(base64.NewDecoder(base64.StdEncoding, encoded), headerBytes)
	switch mediaType {
	case "image/png":
		return png.DecodeConfig(r)
	case "image/jpeg":
		return jpeg.DecodeConfig(r)
	case "image/gif":
		return gif.DecodeConfig(r)
	case "image/webp":
		return webp.DecodeConfig(r)
	default:
		return image.Config{}, image.ErrFormat
	}
}

// kiro.rs approximates vision input as one token per 750 pixels after scaling.
func estimateImageTokens(mediaType, data string) int {
	cfg, err := imageHeader(mediaType, data)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 1600
	}
	return visionTokens(cfg)
}

func visionTokens(cfg image.Config) int {
	w, h := float64(cfg.Width), float64(cfg.Height)
	scale := min(1, imageLongSide/max(w, h))
	return max(1, int(math.Round(w*h*scale*scale/750)))
}
