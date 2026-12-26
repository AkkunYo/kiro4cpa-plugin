// Loaded by scripts/check_cpa_refusal.py with a temporary Go module file.
package kiro

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin"
)

func TestCPARefusalCompatibility(t *testing.T) {
	for _, tc := range []struct{ name, metadata, code, message string }{
		{"access", accessDeniedMetadata, "model_access_restricted", "Your access to this model is restricted."},
		{"policy", `{"stopReason":"CONTENT_FILTERED","stopDetails":{"refusal":{"category":"cyber","explanation":"Bearer private-marker"}}}`, "cyber", "Kiro refused this request."},
		{"unknown", `{"stopReason":"CONTENT_FILTERED"}`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := eventFrame("messageMetadataEvent", tc.metadata)
			s := stubStream(t, &streamStub{status: 200, reads: []hostapi.StreamChunk{{Payload: frame, Done: true}}})
			if !streamCall(t, pingRequest).OK || waitClosed(t, s) != "" {
				t.Fatal("plugin failed to return a refusal")
			}
			r := translateRefusal(t, s.emitted)
			if r.Status != "incomplete" || r.Details.Reason != "content_filter" {
				t.Fatal("expected an incomplete content_filter response")
			}
			if os.Getenv("CPA_COMPAT_VERSION") == "v8.1.37" || tc.code == "" {
				if r.Error != nil {
					t.Fatal("unexpected error details")
				}
			} else if r.Error == nil || r.Error.Code != tc.code || r.Error.Message != tc.message {
				t.Fatalf("missing or incorrect refusal details for %s", tc.name)
			}
		})
	}
}

type cpaResponse struct {
	Status  string
	Details struct{ Reason string } `json:"incomplete_details"`
	Error   *struct{ Code, Message string }
}

func translateRefusal(t *testing.T, chunks []string) cpaResponse {
	t.Helper()
	var state any
	var stream bytes.Buffer
	req := []byte(`{"model":"auto","input":"ping","stream":true}`)
	for _, chunk := range chunks {
		out := builtin.Registry().TranslateStream(t.Context(), translator.FormatClaude, translator.FormatOpenAIResponse,
			"auto", req, []byte(pingRequest), []byte(chunk), &state)
		for _, event := range out {
			stream.Write(event)
		}
	}
	if bytes.Contains(stream.Bytes(), []byte("private-marker")) {
		t.Fatal("unfiltered metadata reached Responses")
	}
	var responses []cpaResponse
	for line := range bytes.Lines(stream.Bytes()) {
		data, ok := bytes.CutPrefix(line, []byte("data: "))
		if !ok {
			continue
		}
		var frame struct {
			Type     string
			Response cpaResponse
		}
		if err := json.Unmarshal(data, &frame); err != nil {
			t.Fatal(err)
		}
		switch frame.Type {
		case "response.incomplete":
			responses = append(responses, frame.Response)
		case "response.completed", "response.failed":
			t.Fatalf("unexpected terminal event %q", frame.Type)
		}
	}
	if len(responses) != 1 {
		t.Fatalf("got %d incomplete responses, want 1", len(responses))
	}
	return responses[0]
}
