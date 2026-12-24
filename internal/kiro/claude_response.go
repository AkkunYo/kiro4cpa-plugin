package kiro

import (
	"encoding/json"
	"strings"
)

// responseCollector folds a complete Kiro event stream into one Claude message.
type responseCollector struct {
	responseState
	text      strings.Builder
	reasoning strings.Builder
	signature string
	tools     toolAccumulator
}

func (c *responseCollector) add(ev Event) {
	c.observe(ev)
	if c.streamErr != nil {
		return
	}
	switch {
	case ev.Assistant != nil:
		c.text.WriteString(ev.Assistant.Content)
	case ev.Reasoning != nil:
		c.reasoning.WriteString(ev.Reasoning.Text)
		if ev.Reasoning.Signature != "" {
			c.signature = ev.Reasoning.Signature
		}
	case ev.ToolUse != nil:
		_, c.streamErr = c.tools.add(*ev.ToolUse)
	}
}

func (c *responseCollector) validate() *StreamError {
	if c.streamErr != nil {
		return c.streamErr
	}
	if c.stopReason == "refusal" && len(c.tools.order) > 0 {
		return &StreamError{Kind: "error", Code: "ContentFiltered", Message: "upstream refused a response containing tool calls"}
	}
	return c.tools.finish()
}

func (c *responseCollector) message(conv convertedRequest) []byte {
	text := c.text.String()
	thinking := c.reasoning.String()
	if conv.Thinking && thinking == "" {
		thinking, text = extractThinking(text)
	}
	if !conv.Thinking {
		thinking = ""
	}
	content := []map[string]any{}
	if thinking != "" {
		block := map[string]any{"type": "thinking", "thinking": thinking}
		if c.signature != "" {
			block["signature"] = c.signature
		}
		content = append(content, block)
	}
	if text != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	for _, id := range c.tools.order {
		t := c.tools.tools[id]
		input := json.RawMessage(t.arguments())
		name := t.name
		if original, ok := conv.ToolNames[name]; ok {
			name = original
		}
		content = append(content, map[string]any{"type": "tool_use", "id": id, "name": name, "input": input})
	}
	stop := c.completionReason(len(c.tools.order) > 0)
	var output tokenEstimate
	output.add(c.text.String() + c.reasoning.String())
	for _, id := range c.tools.order {
		output.add(c.tools.tools[id].input.String())
	}
	out, _ := json.Marshal(map[string]any{
		"id": "msg_" + strings.ReplaceAll(newUUID(), "-", ""), "type": "message", "role": "assistant",
		"model": conv.responseModel(), "content": content, "stop_reason": stop, "stop_sequence": nil,
		"usage": usageFields(c.usage, conv.InputTokens, output.tokens()),
	})
	return out
}

// usageFields prefers Kiro's real token counts; input_tokens excludes cached
// tokens, matching Anthropic's usage semantics.
func usageFields(u TokenUsage, estimatedInput, estimatedOutput int) map[string]int64 {
	if u == (TokenUsage{}) {
		return map[string]int64{"input_tokens": int64(estimatedInput), "output_tokens": int64(estimatedOutput)}
	}
	count := func(v *int64, fallback int64) int64 {
		if v == nil {
			return fallback
		}
		return max(*v, 0)
	}
	read, write := count(u.CacheReadInputTokens, 0), count(u.CacheWriteInputTokens, 0)
	// The local estimate covers the whole prompt, including any cached tokens.
	uncached := max(0, max(0, int64(estimatedInput)-read)-write)
	return map[string]int64{
		"input_tokens":                count(u.UncachedInputTokens, uncached),
		"output_tokens":               count(u.OutputTokens, int64(estimatedOutput)),
		"cache_read_input_tokens":     read,
		"cache_creation_input_tokens": write,
	}
}
