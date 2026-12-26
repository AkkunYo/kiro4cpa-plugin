package kiro

import (
	"bytes"
	"encoding/json"
	"maps"
	"testing"
)

func TestRefusalDetails(t *testing.T) {
	const access = "Your access to this model is restricted."
	const generic = "Kiro refused this request."
	for _, tc := range []struct {
		name, refusal, category, explanation string
	}{
		{"access", `{"explanation":"Your access to this model is restricted."}`, "model_access_restricted", access},
		{"no period", `{"category":{},"explanation":" Your access to this model is restricted "}`, "model_access_restricted", access},
		{"policy", `{"category":"cyber","explanation":"Blocked by policy.","debug":"private-marker"}`, "cyber", "Blocked by policy."},
		{"classifier", `{"category":"frontier_llm","explanation":"Blocked by safety classifiers."}`, "frontier_llm", "Blocked by safety classifiers."},
		{"credentials", `{"category":"bio","explanation":"Authorization: Bearer private-marker\nuser@example.org"}`, "bio", generic},
		{"untrusted category", `{"category":"private-marker","explanation":"private-marker"}`, "content_filter", generic},
		{"forged access category", `{"category":"model_access_restricted","explanation":"Your access to this model is restricted. private-marker"}`, "content_filter", generic},
		{"no details", `null`, "", ""},
		{"empty", `{"category":"","explanation":" "}`, "", ""},
		{"malformed", `"private-marker"`, "", ""},
		{"wrong type", `{"explanation":{"data":"private-marker"}}`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := &MetadataEvent{StopReason: "CONTENT_FILTERED", StopDetails: json.RawMessage(`{"refusal":` + tc.refusal + `}`)}
			checkRefusal(t, []*MetadataEvent{metadata, {TokenUsage: &TokenUsage{OutputTokens: new(int64)}}}, "refusal", tc.category, tc.explanation)
		})
	}
}

func TestRefusalFrameOrder(t *testing.T) {
	var denied MetadataEvent
	if err := json.Unmarshal([]byte(accessDeniedMetadata), &denied); err != nil {
		t.Fatal(err)
	}
	other := &MetadataEvent{StopReason: "CONTENT_FILTERED", StopDetails: json.RawMessage(`{"refusal":{"category":"bio"}}`)}
	ignored := &MetadataEvent{StopReason: "END_TURN", StopDetails: denied.StopDetails}
	checkRefusal(t, []*MetadataEvent{ignored}, "end_turn", "", "")
	checkRefusal(t, []*MetadataEvent{other, ignored}, "refusal", "bio", "Kiro refused this request.")
	for _, frames := range [][]*MetadataEvent{{other, &denied}, {&denied, other}, {&denied, {StopReason: "CONTENT_FILTERED"}}} {
		checkRefusal(t, frames, "refusal", "model_access_restricted", "Your access to this model is restricted.")
	}
}

func checkRefusal(t *testing.T, frames []*MetadataEvent, reason, category, explanation string) {
	t.Helper()
	conv := convertedRequest{ModelID: "test"}
	var c responseCollector
	s := newSSEStream(conv)
	for _, frame := range frames {
		c.add(Event{Metadata: frame})
		s.handle(Event{Metadata: frame})
	}
	events := s.finish()
	if len(events) != 2 || events[0].name != "message_delta" || events[1].name != "message_stop" {
		t.Fatal("unexpected end of stream")
	}
	if want := category == "model_access_restricted"; c.modelRestricted != want || s.modelRestricted != want {
		t.Fatal("incorrect model access decision")
	}
	var delta struct {
		Delta json.RawMessage `json:"delta"`
	}
	stream := bytes.TrimPrefix(sseChunks(events)[1], []byte("data: "))
	if err := json.Unmarshal(stream, &delta); err != nil {
		t.Fatal(err)
	}
	message := c.message(conv)
	for mode, raw := range map[string][]byte{"buffered": message, "stream": delta.Delta} {
		var got struct {
			Reason  string            `json:"stop_reason"`
			Details map[string]string `json:"stop_details"`
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		var want map[string]string
		if category != "" {
			want = map[string]string{"type": "refusal", "category": category, "explanation": explanation}
		}
		if got.Reason != reason || !maps.Equal(got.Details, want) || bytes.Contains(raw, []byte(`"stop_details"`)) != (want != nil) {
			t.Errorf("%s: got %s %v, want %s %v", mode, got.Reason, got.Details, reason, want)
		}
	}
	if bytes.Contains(message, []byte("private-marker")) || bytes.Contains(stream, []byte("private-marker")) {
		t.Fatal("leaked untrusted metadata")
	}
}
