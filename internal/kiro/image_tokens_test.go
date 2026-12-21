package kiro

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func encodeTestImage(t *testing.T, format string, img image.Image) string {
	t.Helper()
	var buf bytes.Buffer
	var err error
	switch format {
	case "png":
		err = png.Encode(&buf, img)
	case "jpeg":
		err = jpeg.Encode(&buf, img, nil)
	case "gif":
		err = gif.Encode(&buf, img, nil)
	default:
		t.Fatalf("unsupported test image %s", format)
	}
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func imageBlockJSON(format, data string) string {
	return fmt.Sprintf(`{"type":"image","source":{"type":"base64","media_type":"image/%s","data":"%s"}}`, format, data)
}

func TestImageTokensFollowDimensions(t *testing.T) {
	for _, tc := range []struct {
		format     string
		w, h, want int
	}{
		{"png", 750, 500, 500},
		{"jpeg", 750, 500, 500},
		{"jpeg", 2000, 1000, 1639},
		{"png", 1000, 2000, 1639},
		{"gif", 1, 1, 1},
	} {
		t.Run(fmt.Sprintf("%s-%dx%d", tc.format, tc.w, tc.h), func(t *testing.T) {
			data := encodeTestImage(t, tc.format, image.NewGray(image.Rect(0, 0, tc.w, tc.h)))
			content := "[" + imageBlockJSON(tc.format, data) + "]"
			payload := `{"model":"auto","messages":[{"role":"user","content":` + content + `}]}`
			resp := callHandler[pluginapi.ExecutorResponse](t, pluginabi.MethodExecutorCountTokens, execRequest(payload))
			var got map[string]int
			if err := json.Unmarshal(resp.Payload, &got); err != nil {
				t.Fatal(err)
			}
			want := estimateTokens("") + estimateTokens("[]") + tc.want
			if got["input_tokens"] != want {
				t.Errorf("count_tokens=%d, want %d", got["input_tokens"], want)
			}
			conv, err := convertClaudeRequest([]byte(payload), Credential{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if conv.InputTokens != want {
				t.Errorf("execution estimate=%d, want %d", conv.InputTokens, want)
			}
		})
	}
}

func TestImageTokensKeepSurroundingContent(t *testing.T) {
	data := encodeTestImage(t, "png", image.NewGray(image.Rect(0, 0, 750, 500)))
	img := imageBlockJSON("png", data)
	for _, tc := range []struct {
		name, content string
		extra         int
	}{
		{"mixed", `[{"type":"text","text":"看图"},%s,{"type":"text","text":"hello"},%s]`, 1000},
		{"tool", `[{"type":"tool_result","tool_use_id":"one","content":[%s,{"type":"text","text":"text"}]}]`, 500},
		{"base64 text", `[{"type":"text","text":"` + data + `"}]`, 0},
		{"tool input", `[{"type":"tool_use","input":` + img + `}]`, 0},
		{"invalid header", `[%s]`, 1600},
		{"webp", `[%s]`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block := img
			switch tc.name {
			case "invalid header":
				block = imageBlockJSON("png", strings.Repeat("X", 500000))
			case "webp":
				block = imageBlockJSON("webp", "UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
			}
			raw := strings.ReplaceAll(tc.content, "%s", block)
			want := estimateTokens("") + estimateTokens(strings.ReplaceAll(tc.content, "%s", "")) + tc.extra
			got := estimateRequestTokens(claudeRequest{Messages: []claudeMessage{{Role: "user", Content: json.RawMessage(raw)}}})
			if got != want {
				t.Errorf("got %d, want %d", got, want)
			}
		})
	}
}
