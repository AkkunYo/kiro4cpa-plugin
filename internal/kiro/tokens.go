package kiro

// estimateTokens follows kiro.rs: about 1.5 CJK characters or 4 other characters per token.
func estimateTokens(s string) int {
	var e tokenEstimate
	e.add(s)
	return e.tokens()
}

func estimateRequestTokens(r claudeRequest) int {
	total := estimateTokens(r.systemText())
	for _, m := range r.Messages {
		total += estimateContentTokens(m.Content)
	}
	for _, t := range r.Tools {
		total += estimateTokens(t.Name + t.Description + string(t.InputSchema))
	}
	return total
}

// tokenEstimate rounds once over all fragments, so chunk sizes cannot inflate usage.
type tokenEstimate struct{ cjk, other int }

func (e *tokenEstimate) add(s string) {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			e.cjk++
		} else {
			e.other++
		}
	}
}
func (e *tokenEstimate) tokens() int { return max(1, (e.cjk*2+2)/3+(e.other+3)/4) }
