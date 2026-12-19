package kiro

import (
	"cmp"
	"strings"
)

// responseState keeps completion and usage semantics identical for both paths.
type responseState struct {
	usage       TokenUsage
	stopReason  string
	nativeStop  string
	contextFull bool
	streamErr   *StreamError
}

func (s *responseState) observe(ev Event) {
	switch {
	case ev.Metadata != nil:
		if u := ev.Metadata.TokenUsage; u != nil {
			// Both metadata frame types can appear in the same response.
			s.usage.UncachedInputTokens = cmp.Or(u.UncachedInputTokens, s.usage.UncachedInputTokens)
			s.usage.OutputTokens = cmp.Or(u.OutputTokens, s.usage.OutputTokens)
			s.usage.CacheReadInputTokens = cmp.Or(u.CacheReadInputTokens, s.usage.CacheReadInputTokens)
			s.usage.CacheWriteInputTokens = cmp.Or(u.CacheWriteInputTokens, s.usage.CacheWriteInputTokens)
		}
		if reason := strings.TrimSpace(ev.Metadata.StopReason); reason != "" {
			s.nativeStop = strings.ToUpper(reason)
			if s.nativeStop == "CONTENT_FILTERED" {
				s.stopReason = "refusal"
			}
		}
	case ev.ContextUsage != nil:
		s.contextFull = s.contextFull || ev.ContextUsage.ContextUsagePercentage >= 100
	case ev.Err != nil:
		if ev.Err.Code == "ContentLengthExceededException" {
			if s.stopReason != "refusal" {
				s.stopReason = "max_tokens"
			}
		} else if s.streamErr == nil {
			s.streamErr = ev.Err
		}
	}
}

func (s *responseState) completionReason(hasTools bool) string {
	if s.stopReason != "" {
		return s.stopReason
	}
	switch s.nativeStop {
	case "MAX_TOKENS", "MODEL_CONTEXT_WINDOW_EXCEEDED", "STOP_SEQUENCE":
		return strings.ToLower(s.nativeStop)
	case "":
		if s.contextFull {
			return "model_context_window_exceeded"
		}
	}
	if hasTools {
		return "tool_use"
	}
	return "end_turn"
}

func toolStreamError(message string) *StreamError {
	// Never include raw arguments: they can contain client secrets or file data.
	return &StreamError{Kind: "error", Code: "InvalidToolUse", Message: message}
}
