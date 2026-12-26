package kiro

import (
	"cmp"
	"math"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// responseState keeps completion and usage semantics identical for both paths.
type responseState struct {
	usage           TokenUsage
	credits         *float64
	stopReason      string
	refusal         *refusalDetails
	modelRestricted bool
	nativeStop      string
	contextFull     bool
	streamErr       *StreamError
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
			if s.nativeStop == "CONTENT_FILTERED" && !s.modelRestricted {
				s.stopReason = "refusal"
				if details := ev.Metadata.safeRefusal(); details != nil {
					s.refusal = details
					s.modelRestricted = details.Category == restrictedCategory
				}
			}
		}
	case ev.Metering != nil:
		// Kiro reports additive charges, unlike the token snapshots above.
		m := ev.Metering
		unit := firstNonEmpty(m.Unit, m.UnitPlural)
		if m.Usage != nil && *m.Usage >= 0 && (strings.EqualFold(unit, "credit") || strings.EqualFold(unit, "credits")) {
			if s.credits == nil {
				s.credits = new(float64)
			}
			*s.credits += *m.Usage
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

// Attach the total only once, after validating the complete response. CPA
// namespaces the measurement with the plugin ID and accounts for tokens separately.
func (s *responseState) measurements() []pluginapi.UsageMeasurement {
	if s.credits == nil || math.IsInf(*s.credits, 0) {
		return nil
	}
	return []pluginapi.UsageMeasurement{{Name: "credits", Unit: "credits", Value: s.credits}}
}

func (s *responseState) addStopFields(dst map[string]any, hasTools bool) {
	dst["stop_reason"] = s.completionReason(hasTools)
	dst["stop_sequence"] = nil
	if s.refusal != nil {
		dst["stop_details"] = s.refusal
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
