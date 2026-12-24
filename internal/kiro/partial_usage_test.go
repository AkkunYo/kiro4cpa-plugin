package kiro

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPartialUsageEstimates(t *testing.T) {
	for _, tc := range []struct {
		name, report               string
		input, output, read, write int64
	}{
		{"input only", `{"uncachedInputTokens":15}`, 15, 75, 0, 0},
		{"null output", `{"uncachedInputTokens":15,"outputTokens":null}`, 15, 75, 0, 0},
		{"output only", `{"outputTokens":40}`, 100, 40, 0, 0},
		{"cache only", `{"cacheReadInputTokens":30,"cacheWriteInputTokens":10}`, 60, 75, 30, 10},
		{"cache exceeds estimate", `{"cacheReadInputTokens":101,"outputTokens":0}`, 0, 0, 101, 0},
		{"zero input", `{"uncachedInputTokens":0,"cacheReadInputTokens":50}`, 0, 75, 50, 0},
		{"zero output", `{"outputTokens":0,"cacheWriteInputTokens":25}`, 75, 0, 0, 25},
		{"reported counts", `{"uncachedInputTokens":18,"outputTokens":5,"cacheReadInputTokens":33}`, 18, 5, 33, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var usage TokenUsage
			if err := json.Unmarshal([]byte(tc.report), &usage); err != nil {
				t.Fatal(err)
			}
			conv := convertedRequest{InputTokens: 100}
			text := Event{Assistant: &AssistantResponseEvent{Content: strings.Repeat("abc", 100)}}
			meta := Event{Metadata: &MetadataEvent{TokenUsage: &usage}}
			c := responseCollector{}
			c.add(text)
			c.add(meta)
			var msg struct {
				Usage map[string]int64 `json:"usage"`
			}
			if err := json.Unmarshal(c.message(conv), &msg); err != nil {
				t.Fatal(err)
			}
			events := runSSE(conv, text, meta)
			stream := events[len(events)-2].data["usage"].(map[string]int64)
			for mode, u := range map[string]map[string]int64{"stream": stream, "buffered": msg.Usage} {
				got := [4]int64{u["input_tokens"], u["output_tokens"], u["cache_read_input_tokens"], u["cache_creation_input_tokens"]}
				if want := [4]int64{tc.input, tc.output, tc.read, tc.write}; got != want || len(u) != 4 {
					t.Errorf("%s: got %v want %v", mode, got, want)
				}
			}
		})
	}
}

func TestClaude56RequestRouting(t *testing.T) {
	for _, family := range []string{"claude-sonnet-5", "claude-opus-5"} {
		for _, suffix := range []string{"-6", ".6"} {
			raw := `{"model":"` + family + suffix + `","thinking":{"type":"adaptive"},"output_config":{"effort":"high"},"messages":[{"role":"user","content":"ping"}]}`
			conv, err := convertClaudeRequest([]byte(raw), Credential{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			fields := conv.Payload.AdditionalModelRequestFields
			if conv.ModelID != family+".6" || conv.Payload.ConversationState.CurrentMessage.UserInputMessage.ModelID != conv.ModelID || fields == nil || fields.OutputConfig == nil || fields.OutputConfig.Effort != "high" {
				t.Errorf("%s: unexpected model or reasoning fields: %s %+v", family+suffix, conv.ModelID, fields)
			}
		}
	}
}
