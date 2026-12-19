package kiro

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
)

// Decode the actual JSON boundary, including the old host's Payload field.
type measuredOutput struct {
	Payload      []byte
	Measurements []struct {
		Name, Unit string
		Value      *float64
	} `json:"usage_measurements"`
}

func TestExecutorCreditMeasurements(t *testing.T) {
	for _, tc := range []struct {
		name   string
		events []string
		want   float64
	}{
		{"fraction", []string{`{"unit":"credit","unitPlural":"credits","usage":0.0169543708291874}`}, 0.0169543708291874},
		{"total", []string{`{"unit":"Credit","usage":0.25}`, `{"unitPlural":"credits","usage":0.125}`, `{"unit":"credit","usage":0.125}`}, 0.5},
		{"explicit zero", []string{`{"unit":"credits","usage":0}`}, 0},
		{"no event", nil, -1},
		{"absent", []string{`{"unit":"credit"}`, `{"unit":"credit","usage":null}`}, -1},
		{"invalid", []string{`{"unit":"requests","usage":1}`, `{"unit":"credit","usage":-1}`, `{"usage":7}`}, -1},
		{"overflow", []string{`{"unit":"credit","usage":1e308}`, `{"unit":"credit","usage":1e308}`}, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frames := [][]byte{eventFrame("assistantResponseEvent", `{"content":"OK"}`)}
			for _, e := range tc.events {
				frames = append(frames, eventFrame("meteringEvent", e))
			}
			frames = append(frames, eventFrame("messageMetadataEvent", usageFixture))
			b := kiroBody(frames...)
			stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				return &hostapi.HTTPResponse{StatusCode: 200, Body: b}, nil
			})
			buffered := callHandler[measuredOutput](t, pluginabi.MethodExecutorExecute, execRequest(pingRequest))
			streamed := measuredStream(t, b, false)
			for name, out := range map[string]measuredOutput{"buffered": buffered, "streamed": streamed} {
				if !bytes.Contains(out.Payload, []byte(`"cache_read_input_tokens":5`)) || bytes.Contains(out.Payload, []byte("usage_measurements")) {
					t.Errorf("%s: client payload changed", name)
				}
				if tc.want < 0 {
					if out.Measurements != nil {
						t.Errorf("%s: unexpected %v", name, out.Measurements)
					}
					continue
				}
				if len(out.Measurements) != 1 {
					t.Errorf("%s: got %d measurements, want 1", name, len(out.Measurements))
					continue
				}
				m := out.Measurements[0]
				if m.Name != "credits" || m.Unit != "credits" || m.Value == nil || *m.Value != tc.want {
					t.Errorf("%s: unexpected measurement %+v", name, m)
				}
			}
		})
	}
}

func measuredStream(t *testing.T, body []byte, wantErr bool) measuredOutput {
	t.Helper()
	s := stubStream(t, &streamStub{status: 200, reads: []hostapi.StreamChunk{{Payload: body[:3]}, {Payload: body[3:], Done: true}}})
	hostStreamEmit = hostapi.StreamEmit
	prev := hostapi.HostCall
	t.Cleanup(func() { hostapi.HostCall = prev })
	var out measuredOutput
	hostapi.HostCall = func(method string, raw []byte) ([]byte, error) {
		var chunk measuredOutput
		if method != pluginabi.MethodHostStreamEmit || json.Unmarshal(raw, &chunk) != nil || len(chunk.Payload) == 0 {
			t.Error("invalid stream emit callback")
		}
		out.Payload = append(out.Payload, chunk.Payload...)
		out.Measurements = append(out.Measurements, chunk.Measurements...)
		return []byte(`{"ok":true}`), nil
	}
	if !streamCall(t, pingRequest).OK {
		t.Fatal("failed to start stream")
	}
	if msg := waitClosed(t, s); (msg != "") != wantErr {
		t.Fatalf("unexpected close: %q", msg)
	}
	return out
}

func TestFailedStreamOmitsCredits(t *testing.T) {
	body := kiroBody(eventFrame("meteringEvent", `{"unit":"credit","usage":1}`), eventFrame("assistantResponseEvent", `{"content":"partial"}`))
	if out := measuredStream(t, body[:len(body)-1], true); len(out.Measurements) != 0 {
		t.Fatal("reported final cost for incomplete stream")
	}
}
