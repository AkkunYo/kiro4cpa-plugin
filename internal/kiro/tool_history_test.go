package kiro

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestToolReferenceWireAndHistoricalReplay(t *testing.T) {
	name := strings.Repeat("long_mcp_name_", 7)
	request := `{"model":"auto","tools":[{"name":"%[1]s"}],"messages":[
		{"role":"user","content":"find the tool"},
		{"role":"assistant","content":[{"type":"tool_use","id":"find:1","name":"ToolSearch"}]},
		{"role":"user","content":[{"type":"image","source":{"media_type":"image/png","data":"A"}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"find:1","content":[
			{"type":"text","text":"before"},{"type":"tool_reference","tool_name":"%[1]s","extra":7},
			{"type":"image","source":{"media_type":"image/png","data":"B"}},{"type":"text","text":"after"}]}]}%[2]s]}`
	for _, history := range []bool{false, true} {
		extra := ""
		if history {
			extra = `,{"role":"assistant","content":"found it"},{"role":"user","content":"continue"}`
		}
		raw := fmt.Sprintf(request, name, extra)
		if history {
			raw = strings.Replace(raw, fmt.Sprintf(`"tools":[{"name":"%s"}]`, name), `"tools":[]`, 1)
		}
		c := mustConvert(t, raw)
		st := c.Payload.ConversationState
		u := &st.CurrentMessage.UserInputMessage
		wireName := ""
		for short, original := range c.ToolNames {
			if original == name {
				wireName = short
			}
		}
		if len(wireName) != 63 || (!history && u.UserInputMessageContext.Tools[0].ToolSpecification.Name != wireName) {
			t.Fatalf("bad tool name mapping: %#v", c.ToolNames)
		}
		if history {
			u = st.History[2].UserInputMessage
		}
		if len(u.Images) != 2 || u.Images[0].Source.Bytes != "A" || u.Images[1].Source.Bytes != "B" {
			t.Fatalf("bad image placement: %+v", u.Images)
		}
		result := u.UserInputMessageContext.ToolResults[0]
		if id := st.History[1].AssistantResponseMessage.ToolUses[0].ToolUseID; id == "find:1" || result.ToolUseID != id {
			t.Fatalf("tool ID mapping not paired: %q / %q", id, result.ToolUseID)
		}
		data, err := json.Marshal(result.Content)
		want := fmt.Sprintf(`[{"text":"before"},{"extra":7,"tool_name":"%s","type":"tool_reference"},{"text":"[image #2 attached to this message]\nafter"}]`, wireName)
		if err != nil || string(data) != want {
			t.Fatalf("history=%v: tool contents %s, want %s, error: %v", history, data, want, err)
		}
	}
}

func TestToolReferenceValidation(t *testing.T) {
	const req = `{"tools":[{"name":"Read"},{"name":"read"}],"messages":[
		{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"ToolSearch"}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":[%s]}]}]}`
	for _, name := range []string{"unloaded", "read", "", " "} {
		if _, err := convertClaudeRequest([]byte(fmt.Sprintf(req, fmt.Sprintf(`{"type":"tool_reference","tool_name":%q}`, name))), socialCred, nil); err == nil {
			t.Errorf("accepted invalid current reference %q", name)
		}
	}
	if _, err := convertClaudeRequest([]byte(fmt.Sprintf(req, `{"type":"tool_reference"}`)), socialCred, nil); err == nil {
		t.Fatal("accepted missing tool_name")
	}
	c := mustConvert(t, fmt.Sprintf(req, `{"type":"tool_reference","tool_name":"Read"}`))
	if definitions := c.Payload.ConversationState.CurrentMessage.UserInputMessage.UserInputMessageContext.Tools; len(definitions) != 2 || definitions[0].ToolSpecification.Name != "Read" {
		t.Fatalf("expected first declared spelling and search placeholder: %+v", definitions)
	}
}

func TestToolHistoryPairsOnlyAdjacentTurns(t *testing.T) {
	c := mustConvert(t, `{"messages":[
		{"role":"assistant","content":[{"type":"thinking","thinking":"plan","signature":"real-signature"},{"type":"tool_use","id":"stale","name":"A"},{"type":"tool_use","id":"reused","name":"B"}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"ghost","content":[{"type":"image","source":{"media_type":"image/png","data":"orphan"}}]},{"type":"tool_result","tool_use_id":"reused","content":"first"},{"type":"tool_result","tool_use_id":"reused","content":[{"type":"image","source":{"media_type":"image/png","data":"duplicate"}}]}]},
		{"role":"assistant","content":[{"type":"tool_use","id":"reused","name":"C"},{"type":"tool_use","id":"reused","name":"D"},{"type":"tool_use","id":"","name":"empty-id"},{"type":"tool_use","name":"missing-id"}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"stale","content":"too late"},{"type":"tool_result","tool_use_id":"reused","content":"second"},{"type":"tool_result","content":"missing"},{"type":"tool_result","tool_use_id":"","content":"empty"}]}]}`)
	st := c.Payload.ConversationState
	a := st.History[0].AssistantResponseMessage
	h := st.History[1].UserInputMessage
	b := st.History[2].AssistantResponseMessage
	final := st.CurrentMessage.UserInputMessage.UserInputMessageContext.ToolResults
	if len(a.ToolUses) != 1 || a.ToolUses[0].Name != "B" || a.ReasoningContent == nil || len(h.Images) != 0 ||
		len(h.UserInputMessageContext.ToolResults) != 1 || string(h.UserInputMessageContext.ToolResults[0].Content[0]["text"]) != `"first"` {
		t.Fatalf("bad historical pairing: %+v / %+v", a, h)
	}
	const empty = "toolu_e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b78"
	if len(b.ToolUses) != 2 || b.ToolUses[0].Name != "C" || b.ToolUses[1].ToolUseID != empty ||
		len(final) != 2 || final[0].ToolUseID != "reused" || final[1].ToolUseID != empty ||
		string(final[0].Content[0]["text"]) != `"second"` || string(final[1].Content[0]["text"]) != `"empty"` {
		t.Fatalf("bad final pairing: %+v / %+v", b, final)
	}
}

func TestToolIDWireLimits(t *testing.T) {
	valid := strings.Repeat("Z", 62) + "_-"
	if historyToolID(valid) != valid {
		t.Fatal("changed valid 64-byte ID")
	}
	for _, id := range []string{valid + "a", "a.b", "a:b", "a/b", "has space", "\u2603"} {
		mapped := historyToolID(id)
		if !strings.HasPrefix(mapped, "toolu_") || len(mapped) != 64 || historyToolID(mapped) != mapped {
			t.Errorf("invalid mapped ID for %q: %q", id, mapped)
		}
	}
}

func TestToolHistoryMatchesClientIDsBeforeMapping(t *testing.T) {
	raw := "search:1"
	wire := historyToolID(raw)
	withCall := func(id, name string) string {
		return fmt.Sprintf(`{"type":"tool_use","id":%q,"name":%q}`, id, name)
	}
	withResult := func(id string) string {
		return fmt.Sprintf(`{"type":"tool_result","tool_use_id":%q,"content":"ok"}`, id)
	}
	turn := func(calls, results string) string {
		return fmt.Sprintf(`{"role":"assistant","content":[%s]},{"role":"user","content":[%s]}`, calls, results)
	}
	payload := func(turns ...string) string {
		return `{"messages":[` + strings.Join(turns, ",") + `]}`
	}
	both := withCall(raw, "mapped") + "," + withCall(wire, "literal")
	st := mustConvert(t, payload(turn(both, withResult(wire)))).Payload.ConversationState
	if calls := st.History[0].AssistantResponseMessage.ToolUses; len(calls) != 1 || calls[0].Name != "literal" {
		t.Fatalf("wrong call received the result: %+v", calls)
	}
	st = mustConvert(t, payload(turn(withCall(raw, "mapped"), withResult(wire)))).Payload.ConversationState
	if len(st.History[0].AssistantResponseMessage.ToolUses) != 0 || len(st.CurrentMessage.UserInputMessage.UserInputMessageContext.ToolResults) != 0 {
		t.Fatal("accepted an orphan that only matches after mapping")
	}
	if _, err := convertClaudeRequest([]byte(payload(turn(both, withResult(wire)+","+withResult(raw)))), socialCred, nil); err == nil || !strings.Contains(err.Error(), "ambiguous tool IDs") {
		t.Fatalf("expected rejection for two matched IDs with one wire ID: %v", err)
	}
	st = mustConvert(t, payload(turn(withCall(raw, "mapped"), withResult(raw)), turn(withCall(wire, "literal"), withResult(wire)))).Payload.ConversationState
	if len(st.History[0].AssistantResponseMessage.ToolUses) != 1 || len(st.History[2].AssistantResponseMessage.ToolUses) != 1 ||
		st.History[1].UserInputMessage.UserInputMessageContext.ToolResults[0].ToolUseID != wire || st.CurrentMessage.UserInputMessage.UserInputMessageContext.ToolResults[0].ToolUseID != wire {
		t.Fatalf("valid independent turns with the same wire ID did not survive: %+v", st)
	}
}
