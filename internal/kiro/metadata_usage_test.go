package kiro

import (
	"encoding/json"
	"testing"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const usageFixture = `{"tokenUsage":{"uncachedInputTokens":11,"outputTokens":7,"cacheReadInputTokens":5,"cacheWriteInputTokens":3}}`

// usageForEventType drives one non-stream call whose upstream emits a single
// usage frame under eventType and returns the usage object the plugin reports.
func usageForEventType(t *testing.T, eventType string) map[string]int {
	t.Helper()
	stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		return &hostapi.HTTPResponse{StatusCode: 200, Body: kiroBody(
			eventFrame("assistantResponseEvent", `{"content":"Hi"}`),
			eventFrame(eventType, usageFixture),
		)}, nil
	})
	resp := callHandler[pluginapi.ExecutorResponse](t, pluginabi.MethodExecutorExecute,
		execRequest(`{"model":"claude-haiku-4-5","messages":[{"role":"user","content":"hi"}]}`))
	var msg struct {
		Usage map[string]int `json:"usage"`
	}
	if err := json.Unmarshal(resp.Payload, &msg); err != nil {
		t.Fatal(err)
	}
	return msg.Usage
}

// TestMetadataEventNamesCarryUsage covers both frame names upstream has used for
// the token usage payload. Accepting only metadataEvent reported every cache
// count as zero, because usage fell back to a local estimate.
func TestMetadataEventNamesCarryUsage(t *testing.T) {
	for _, eventType := range []string{"metadataEvent", "messageMetadataEvent"} {
		usage := usageForEventType(t, eventType)
		if usage["input_tokens"] != 11 || usage["output_tokens"] != 7 ||
			usage["cache_read_input_tokens"] != 5 || usage["cache_creation_input_tokens"] != 3 {
			t.Errorf("%s usage = %v, want real upstream counts", eventType, usage)
		}
	}
}

func TestUnknownEventTypeKeepsStreamUsable(t *testing.T) {
	usage := usageForEventType(t, "someFutureEventType")
	if usage["input_tokens"] <= 0 || usage["output_tokens"] <= 0 || usage["cache_read_input_tokens"] != 0 || usage["cache_creation_input_tokens"] != 0 {
		t.Fatalf("unexpected estimated usage: %v", usage)
	}
}

func TestMetadataStreamReportsUpstreamUsage(t *testing.T) {
	for _, name := range []string{"metadataEvent", "messageMetadataEvent"} {
		ev, err := DecodeEvent(Frame{Headers: map[string]any{":event-type": name}, Payload: []byte(usageFixture)})
		if err != nil {
			t.Fatal(err)
		}
		events := runSSE(convertedRequest{InputTokens: 99}, Event{Assistant: &AssistantResponseEvent{Content: "Hi"}}, ev)
		delta := events[len(events)-2]
		usage, _ := delta.data["usage"].(map[string]int64)
		if delta.name != "message_delta" || usage["input_tokens"] != 11 || usage["output_tokens"] != 7 ||
			usage["cache_read_input_tokens"] != 5 || usage["cache_creation_input_tokens"] != 3 {
			t.Errorf("%s final delta = %+v", name, delta)
		}
	}
}

// Upstream frames describe snapshots for one call. A later partial report
// can correct earlier fields (including to zero) without repeating the rest.
func TestUsageAcrossMetadataFrames(t *testing.T) {
	for _, tc := range []struct {
		name, first, last string
		want              [4]int64
	}{
		{"empty", usageFixture, `{"tokenUsage":{}}`, [4]int64{11, 7, 5, 3}},
		{"null", usageFixture, `{"tokenUsage":{"outputTokens":null}}`, [4]int64{11, 7, 5, 3}},
		{"partial", usageFixture, `{"tokenUsage":{"outputTokens":9}}`, [4]int64{11, 9, 5, 3}},
		{"explicit zero", usageFixture, `{"tokenUsage":{"uncachedInputTokens":0,"cacheReadInputTokens":0}}`, [4]int64{0, 7, 0, 3}},
		{"complete zero", usageFixture, `{"tokenUsage":{"uncachedInputTokens":0,"outputTokens":0,"cacheReadInputTokens":0,"cacheWriteInputTokens":0}}`, [4]int64{}},
		{"split", `{"tokenUsage":{"uncachedInputTokens":11,"cacheReadInputTokens":5}}`, `{"tokenUsage":{"cacheWriteInputTokens":3,"outputTokens":7}}`, [4]int64{11, 7, 5, 3}},
		{"duplicate", usageFixture, usageFixture, [4]int64{11, 7, 5, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(mode string, u map[string]int64) {
				t.Helper()
				got := [4]int64{u["input_tokens"], u["output_tokens"], u["cache_read_input_tokens"], u["cache_creation_input_tokens"]}
				if len(u) != 4 || got != tc.want {
					t.Errorf("%s usage %v, want %v", mode, u, tc.want)
				}
			}
			stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				return &hostapi.HTTPResponse{StatusCode: 200, Body: kiroBody(
					eventFrame("assistantResponseEvent", `{"content":"Hi"}`),
					eventFrame("metadataEvent", tc.first),
					eventFrame("messageMetadataEvent", tc.last),
				)}, nil
			})
			resp := callHandler[pluginapi.ExecutorResponse](t, pluginabi.MethodExecutorExecute, execRequest(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`))
			var msg struct {
				Usage map[string]int64 `json:"usage"`
			}
			if err := json.Unmarshal(resp.Payload, &msg); err != nil {
				t.Fatal(err)
			}
			check("buffered", msg.Usage)
			decode := func(name, body string) Event {
				ev, err := DecodeEvent(Frame{Headers: map[string]any{":event-type": name}, Payload: []byte(body)})
				if err != nil {
					t.Fatal(err)
				}
				return ev
			}
			// Exercise the opposite order of event names in the streaming path.
			events := runSSE(convertedRequest{InputTokens: 99}, Event{Assistant: &AssistantResponseEvent{Content: "Hi"}}, decode("messageMetadataEvent", tc.first), decode("metadataEvent", tc.last))
			delta := events[len(events)-2]
			if delta.name != "message_delta" {
				t.Fatal("missing final usage delta")
			}
			check("stream", delta.data["usage"].(map[string]int64))
		})
	}
}

func TestEmptyMetadataKeepsEstimates(t *testing.T) {
	ev, err := DecodeEvent(Frame{Headers: map[string]any{":event-type": "messageMetadataEvent"}, Payload: []byte(`{"tokenUsage":{"outputTokens":null}}`)})
	if err != nil {
		t.Fatal(err)
	}
	events := runSSE(convertedRequest{InputTokens: 99}, Event{Assistant: &AssistantResponseEvent{Content: "Hi"}}, ev)
	usage := events[len(events)-2].data["usage"].(map[string]int64)
	if usage["input_tokens"] != 99 || usage["output_tokens"] <= 0 || len(usage) != 2 {
		t.Fatalf("empty usage suppressed estimates: %v", usage)
	}
}
