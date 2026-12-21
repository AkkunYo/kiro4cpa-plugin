package kiro

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func imageConfig(t *testing.T, yaml string) registration {
	t.Helper()
	t.Cleanup(func() { _ = config.UpdateFromYAML([]byte("{}")) })
	return callHandler[registration](t, pluginabi.MethodPluginReconfigure, map[string]any{"config_yaml": []byte(yaml)})
}

// Generate textured images so that the test exercises both the dimension and
// encoded-size limits, without checking large binary fixtures into the repo.
func texturedImage(width, height int) *image.RGBA {
	im := image.NewRGBA(image.Rect(0, 0, width, height))
	value := uint32(1)
	for i := 0; i < len(im.Pix); i += 4 {
		value = value*1664525 + 1013904223
		im.Pix[i], im.Pix[i+1], im.Pix[i+2], im.Pix[i+3] = byte(value>>24), byte(value>>16), byte(value>>8), 255
	}
	return im
}

func TestImageResizeRegistration(t *testing.T) {
	reg := imageConfig(t, "image_resize: true")
	for _, f := range reg.Metadata.ConfigFields {
		if f.Name == "image_resize" && f.Type == pluginapi.ConfigFieldTypeBoolean {
			return
		}
	}
	t.Error("missing image_resize panel switch")
}

func TestImageResizeRequest(t *testing.T) {
	data := encodeTestImage(t, "png", texturedImage(420, 300))
	if len(data) <= 400000 {
		t.Fatalf("fixture too small: %d", len(data))
	}
	img := imageBlockJSON("png", data)
	raw := `{"model":"auto","messages":[{"role":"user","content":[` + img + `]},
 {"role":"assistant","content":[{"type":"tool_use","id":"one","name":"view","input":{}}]},
 {"role":"user","content":[{"type":"tool_result","tool_use_id":"one","content":[` + img + `]},` + img + `]}]}`
	imageConfig(t, "{}")
	original := mustConvert(t, raw)
	if got := original.Payload.ConversationState.CurrentMessage.UserInputMessage.Images[0]; got.Format != "png" || got.Source.Bytes != data {
		t.Fatal("compression must be opt-in")
	}
	imageConfig(t, "image_resize: true")
	resized := mustConvert(t, raw)
	state := resized.Payload.ConversationState
	current := state.CurrentMessage.UserInputMessage
	history := state.History[0].UserInputMessage
	if len(current.Images) != 2 || len(history.Images) != 1 || current.Images[0] != current.Images[1] || current.Images[0] != history.Images[0] {
		t.Fatal("image ordering or history lost")
	}
	got := current.Images[0]
	if got.Format != "jpeg" || len(got.Source.Bytes) > 400000 {
		t.Fatalf("oversized attachment still %s, %d chars", got.Format, len(got.Source.Bytes))
	}
	if resized.InputTokens != original.InputTokens {
		t.Fatal("unchanged dimensions changed token estimate")
	}
	if !strings.Contains(string(current.UserInputMessageContext.ToolResults[0].Content[0]["text"]), "image #1") {
		t.Fatal("tool image reference lost")
	}
	imageConfig(t, "image_resize: false")
	if mustConvert(t, raw).Payload.ConversationState.CurrentMessage.UserInputMessage.Images[0].Source.Bytes != data {
		t.Fatal("reconfigure did not restore original bytes")
	}
}

func convertAttachment(t *testing.T, format, data string) kiroImage {
	t.Helper()
	raw := `{"model":"auto","messages":[{"role":"user","content":[` + imageBlockJSON(format, data) + `]}]}`
	return mustConvert(t, raw).Payload.ConversationState.CurrentMessage.UserInputMessage.Images[0]
}

func TestImageResizeLongSide(t *testing.T) {
	imageConfig(t, "image_resize: true")
	data := encodeTestImage(t, "jpeg", texturedImage(1600, 200))
	got := convertAttachment(t, "jpeg", data)
	raw, err := base64.StdEncoding.DecodeString(got.Source.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != 1568 || cfg.Height != 196 || len(got.Source.Bytes) >= len(data) {
		t.Fatalf("got %dx%d (%d chars), want 1568x196 and fewer than %d chars: %v", cfg.Width, cfg.Height, len(got.Source.Bytes), len(data), err)
	}
}

func TestImageResizePassThrough(t *testing.T) {
	imageConfig(t, "image_resize: true")
	png := encodeTestImage(t, "png", image.NewGray(image.Rect(0, 0, 1, 1)))
	header, _ := base64.StdEncoding.DecodeString(png)
	binary.BigEndian.PutUint32(header[16:20], 50000)
	binary.BigEndian.PutUint32(header[20:24], 50000)
	binary.BigEndian.PutUint32(header[29:33], crc32.ChecksumIEEE(header[12:29]))
	transparent := texturedImage(420, 300)
	transparent.Pix[3] = 0
	jpegData := encodeTestImage(t, "jpeg", texturedImage(1700, 40))
	jpg, _ := base64.StdEncoding.DecodeString(jpegData)
	exif := append([]byte("\xff\xd8\xff\xe1\x00\x08Exif\x00\x00"), jpg[2:]...)
	for _, tc := range []struct{ name, format, data string }{
		{"small", "png", png},
		{"transparent", "png", encodeTestImage(t, "png", transparent)},
		{"huge header", "png", base64.StdEncoding.EncodeToString(header)},
		{"exif", "jpeg", base64.StdEncoding.EncodeToString(exif)},
		{"truncated", "jpeg", jpegData[:len(jpegData)/2]},
		{"invalid base64", "jpeg", jpegData + "!"},
		{"gif", "gif", encodeTestImage(t, "gif", image.NewGray(image.Rect(0, 0, 1700, 40)))},
		{"wrong type", "png", jpegData},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := convertAttachment(t, tc.format, tc.data)
			if got.Format != tc.format || got.Source.Bytes != tc.data {
				t.Fatal("unsafe or unnecessary conversion")
			}
		})
	}
}

// High-detail images may need another downscale even after JPEG encoding.
// The fallback usage should describe what the model actually received.
func TestImageResizeFallbackUsesSentDimensions(t *testing.T) {
	imageConfig(t, "image_resize: true")
	data := encodeTestImage(t, "jpeg", texturedImage(1300, 1100))
	img := imageBlockJSON("jpeg", data)
	conv := mustConvert(t, `{"model":"auto","messages":[{"role":"user","content":[`+img+`,`+img+`]}]}`)
	sent := conv.Payload.ConversationState.CurrentMessage.UserInputMessage.Images
	if len(sent) != 2 || len(sent[0].Source.Bytes) > 400000 {
		t.Fatal("large JPEG did not fit")
	}
	raw, err := base64.StdEncoding.DecodeString(sent[0].Source.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width >= 1300 {
		t.Fatalf("expected further downsampling, got %dx%d, %v", cfg.Width, cfg.Height, err)
	}
	want := estimateTokens("") + estimateTokens("[,]") + 2*((cfg.Width*cfg.Height+375)/750)
	if conv.InputTokens != want {
		t.Fatalf("estimated %d, want %d for two %dx%d images", conv.InputTokens, want, cfg.Width, cfg.Height)
	}
}
