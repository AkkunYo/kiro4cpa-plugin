package kiro

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenAIExecutorNativeReasoning(t *testing.T) {
	for _, tc := range []struct {
		format, original, model string
		stream, want            bool
	}{
		{"openai", "{}", "auto", true, true},
		{"openai", "{}", "auto", false, false},
		{"openai-response", "{}", "auto", true, true},
		{"openai", `{"reasoning_effort":" NONE "}`, "auto-thinking", true, false},
		{"openai", `{"reasoning_effort":"none"}`, "auto-thinking", false, false},
		{"openai-response", `{"reasoning":{"effort":"none"}}`, "auto-thinking", true, false},
		{"openai", `{"thinking":{"type":"disabled"}}`, "auto-thinking", true, false},
		{"claude", "{}", "auto", true, false},
	} {
		req := execRequest(`{"model":"` + tc.model + `","messages":[{"role":"user","content":"hello"}]}`)
		req.SourceFormat, req.OriginalRequest, req.Stream = tc.format, []byte(tc.original), tc.stream
		data, _ := json.Marshal(req)
		_, _, converted, env, err := prepareExecution(data)
		if err != nil || env != nil {
			t.Fatalf("prepare: %v %s", err, env)
		}
		ev := Event{Reasoning: &ReasoningContentEvent{Text: "private-plan", Signature: "private-signature"}}
		var content string
		if tc.stream {
			s := newSSEStream(converted)
			for _, event := range append(s.handle(ev), s.finish()...) {
				line, _ := json.Marshal(event.data)
				content += string(line)
			}
		} else {
			var collector responseCollector
			collector.add(ev)
			content = string(collector.message(converted))
		}
		if strings.Contains(content, "private-plan") != tc.want || (!tc.want && strings.Contains(content, "private-signature")) {
			t.Errorf("%+v: %s", tc, content)
		}
	}
}
