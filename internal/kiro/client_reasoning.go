package kiro

import (
	"encoding/json"
	"strings"
)

// CPA may rewrite the model before invoking the executor. Read the original
// client name and output preferences together, keeping the routed ID intact.
func (c *convertedRequest) applyClientPreferences(req executorRPC) {
	requested, _ := req.Metadata["requested_model"].(string)
	c.ResponseModel = strings.TrimSpace(requested)
	var client struct {
		Model           string `json:"model"`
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
	if model := strings.TrimSpace(client.Model); model != "" {
		c.ResponseModel = model
	}
	if req.SourceFormat != "openai" && req.SourceFormat != "openai-response" {
		return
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
