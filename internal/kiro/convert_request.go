package kiro

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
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

func (c convertedRequest) responseModel() string {
	return firstNonEmpty(c.ResponseModel, c.ModelID)
}

func convertClaudeRequest(raw []byte, cred Credential, fields map[string]any) (convertedRequest, error) {
	var req claudeRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return convertedRequest{}, fmt.Errorf("decode claude request: %w", err)
	}
	modelID, suffixThinking := kiroModelID(req.Model)
	messages := trimPrefill(req.Messages)
	if len(messages) == 0 {
		return convertedRequest{}, errNoMessages
	}
	native := nativeReasoningFields(req, modelID, suffixThinking, fields)
	prefix := ""
	if native == nil {
		prefix = thinkingPrefix(req, suffixThinking)
	}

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
	inputTokens := estimateRequestTokens(req)
	if config.Get().ImageResize {
		inputTokens += state.resizeImages()
	}
	return convertedRequest{
		Payload:     kiroPayload{ConversationState: state, ProfileArn: streamingProfileARN(cred), AdditionalModelRequestFields: native},
		ModelID:     modelID,
		Thinking:    thinkingEnabled(req, suffixThinking),
		ToolNames:   toolNames,
		InputTokens: inputTokens,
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
	if !thinkingEnabled(req, suffixThinking) {
		return ""
	}
	modelID, _ := kiroModelID(req.Model)
	t := req.Thinking
	if (t != nil && t.Type == "adaptive") || supportsNativeReasoning(modelID) {
		return fmt.Sprintf("<thinking_mode>adaptive</thinking_mode><thinking_effort>%s</thinking_effort>", reasoningEffort(req, modelID, nil))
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
