package kiro

import (
	"encoding/json"
	"strings"
)

// CPA translates requests to Claude before invoking the executor. Preserve the
// original OpenAI client's output policy independently of upstream prompting.
func (c *convertedRequest) applyClientReasoning(req executorRPC) {
	if req.SourceFormat != "openai" && req.SourceFormat != "openai-response" {
		return
	}
	var client struct {
		ReasoningEffort string `json:"reasoning_effort"`
		Reasoning       struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Thinking struct {
			Type string `json:"type"`
		} `json:"thinking"`
	}
	if json.Unmarshal(req.OriginalRequest, &client) != nil {
		return // without the original request we cannot infer consent from its format
	}
	effort := client.ReasoningEffort
	if req.SourceFormat == "openai-response" {
		effort = client.Reasoning.Effort
	}
	if strings.EqualFold(strings.TrimSpace(effort), "none") || client.Thinking.Type == "disabled" {
		c.Thinking = false
		return
	}
	c.NativeStreamThinking = req.Stream
}
