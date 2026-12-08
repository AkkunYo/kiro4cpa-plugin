package kiro

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/models"
)

const defaultThinkingBudget = 20000

var errNoMessages = errors.New("request has no user message")

type convertedRequest struct {
	Payload              kiroPayload
	ModelID              string // normalized upstream Kiro ID
	ResponseModel        string // client-visible name for response.model
	Thinking             bool
	NativeStreamThinking bool              // OpenAI streams also expose unsolicited native reasoning.
	ToolNames            map[string]string // shortened Kiro name -> client name
	InputTokens          int
}

// responseModel keeps the client's spelling in responses. Older callers that
// only set ModelID keep returning the normalized upstream ID.
func (c convertedRequest) responseModel() string {
	if c.ResponseModel != "" {
		return c.ResponseModel
	}
	return c.ModelID
}

// requestedResponseModel prefers the client body over CPA's rewritten payload
// model, which may already be the upstream alias or a normalized ID.
func requestedResponseModel(original []byte, fallback string) string {
	var body struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(original, &body) == nil {
		if model := strings.TrimSpace(body.Model); model != "" {
			return model
		}
	}
	return fallback
}

func convertClaudeRequest(raw []byte, cred Credential) (convertedRequest, error) {
	var req claudeRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return convertedRequest{}, fmt.Errorf("decode claude request: %w", err)
	}
	modelID, suffixThinking := kiroModelID(req.Model)
	messages := trimPrefill(req.Messages)
	if len(messages) == 0 {
		return convertedRequest{}, errNoMessages
	}
	prefix := thinkingPrefix(req, suffixThinking)

	toolNames := map[string]string{}
	tools := convertTools(req.Tools, toolNames)
	declared := make(map[string]bool, len(tools))
	for _, tool := range tools {
		declared[tool.ToolSpecification.Name] = true
	}
	history, current, err := buildTurns(req, messages, prefix, modelID, toolNames, declared)
	if err != nil {
		return convertedRequest{}, err
	}
	tools = appendPlaceholderTools(tools, history)
	if current.UserInputMessageContext == nil {
		current.UserInputMessageContext = &inputContext{}
	}
	current.UserInputMessageContext.EnvState = &envState{OperatingSystem: "macos", CurrentWorkingDirectory: "/"}
	current.UserInputMessageContext.Tools = tools
	state := conversationState{
		ConversationID:      conversationID(req),
		AgentContinuationID: newUUID(),
		AgentTaskType:       "vibe",
		ChatTriggerType:     "MANUAL",
		CurrentMessage:      currentMessage{UserInputMessage: *current},
		History:             history,
	}
	return convertedRequest{
		Payload:     kiroPayload{ConversationState: state, ProfileArn: streamingProfileARN(cred), AdditionalModelRequestFields: nativeReasoningFields(req, modelID, suffixThinking)},
		ModelID:     modelID,
		Thinking:    thinkingEnabled(req, suffixThinking),
		ToolNames:   toolNames,
		InputTokens: estimateRequestTokens(req),
	}, nil
}

// trimPrefill drops trailing assistant turns: Kiro does not support prefill.
func trimPrefill(messages []claudeMessage) []claudeMessage {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			return messages[:i+1]
		}
	}
	return nil
}

func thinkingPrefix(req claudeRequest, suffixThinking bool) string {
	modelID, _ := kiroModelID(req.Model)
	if nativeReasoningFields(req, modelID, suffixThinking) != nil {
		return ""
	}
	t := req.Thinking
	if t != nil && t.Type == "disabled" {
		return ""
	}
	if !thinkingEnabled(req, suffixThinking) {
		return ""
	}
	if (t != nil && t.Type == "adaptive") || supportsNativeReasoning(modelID) {
		return fmt.Sprintf("<thinking_mode>adaptive</thinking_mode><thinking_effort>%s</thinking_effort>", reasoningEffort(req, modelID))
	}
	budget := defaultThinkingBudget
	if t != nil && t.BudgetTokens > 0 {
		budget = min(t.BudgetTokens, models.MaxThinkingBudget)
	}
	return fmt.Sprintf("<thinking_mode>enabled</thinking_mode><max_thinking_length>%d</max_thinking_length>", budget)
}

func thinkingEnabled(req claudeRequest, suffixThinking bool) bool {
	if req.Thinking != nil && req.Thinking.Type == "disabled" {
		return false
	}
	return suffixThinking || req.Thinking != nil && (req.Thinking.Type == "enabled" || req.Thinking.Type == "adaptive")
}

func hasThinkingTags(s string) bool {
	return strings.Contains(s, "<thinking_mode>") || strings.Contains(s, "<max_thinking_length>")
}
