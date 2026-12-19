package kiro

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type responseModelCase struct {
	name          string
	payloadModel  string
	originalModel string
	metadataModel string
	sourceFormat  string
	wantResponse  string
	wantUpstream  string
}

var responseModelCases = []responseModelCase{
	{
		name:          "dashed client spelling",
		payloadModel:  "claude-opus-5-5",
		originalModel: "claude-opus-5-5",
		wantResponse:  "claude-opus-5-5",
		wantUpstream:  "claude-opus-5.5",
	},
	{
		name:          "CPA alias from OpenAI client",
		payloadModel:  "claude-opus-5.5",
		originalModel: "my-opus",
		metadataModel: "rewritten-model",
		sourceFormat:  "openai",
		wantResponse:  "my-opus",
		wantUpstream:  "claude-opus-5.5",
	},
	{
		name:          "host metadata without original body",
		payloadModel:  "claude-sonnet-4-5",
		metadataModel: " alias-from-cpa ",
		sourceFormat:  "openai-response",
		wantResponse:  "alias-from-cpa",
		wantUpstream:  "claude-sonnet-4.5",
	},
	{
		name:         "no original request",
		payloadModel: "claude-opus-5-5",
		wantResponse: "claude-opus-5.5",
		wantUpstream: "claude-opus-5.5",
	},
}

func (tc responseModelCase) request() executorRPC {
	req := execRequest(`{"model":"` + tc.payloadModel + `","messages":[{"role":"user","content":"hi"}]}`)
	req.SourceFormat = tc.sourceFormat
	if tc.metadataModel != "" {
		req.Metadata = map[string]any{"requested_model": tc.metadataModel}
	}
	if tc.originalModel != "" {
		req.OriginalRequest = []byte(`{"model":"` + tc.originalModel + `","messages":[{"role":"user","content":"hi"}]}`)
	}
	return req
}

func TestResponseModelKeepsClientNameNonStream(t *testing.T) {
	for _, tc := range responseModelCases {
		t.Run(tc.name, func(t *testing.T) {
			seen := stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				return &hostapi.HTTPResponse{StatusCode: 200, Body: eventFrame("assistantResponseEvent", `{"content":"ok"}`)}, nil
			})
			resp := callHandler[pluginapi.ExecutorResponse](t, pluginabi.MethodExecutorExecute, tc.request())

			var msg struct {
				Model string `json:"model"`
			}
			if err := json.Unmarshal(resp.Payload, &msg); err != nil {
				t.Fatal(err)
			}
			if msg.Model != tc.wantResponse {
				t.Fatalf("response model = %q, want %q", msg.Model, tc.wantResponse)
			}
			var sent kiroPayload
			if err := json.Unmarshal((*seen)[0].Body, &sent); err != nil {
				t.Fatal(err)
			}
			if got := sent.ConversationState.CurrentMessage.UserInputMessage.ModelID; got != tc.wantUpstream {
				t.Fatalf("upstream model = %q, want %q", got, tc.wantUpstream)
			}
		})
	}
}

func TestResponseModelKeepsClientNameStream(t *testing.T) {
	for _, tc := range responseModelCases {
		t.Run(tc.name, func(t *testing.T) {
			s := stubStream(t, &streamStub{status: 200, reads: []hostapi.StreamChunk{
				{Payload: eventFrame("assistantResponseEvent", `{"content":"ok"}`), Done: true},
			}})
			var sentBody []byte
			open := hostHTTPDoStream
			hostHTTPDoStream = func(r hostapi.HTTPRequest) (*hostapi.HTTPStreamResponse, error) {
				sentBody = append([]byte(nil), r.Body...)
				return open(r)
			}
			t.Cleanup(func() { hostHTTPDoStream = open })

			req := tc.request()
			req.StreamID = "out-1"
			raw, _ := json.Marshal(req)
			out, err := HandleMethod(pluginabi.MethodExecutorExecuteStream, raw)
			if err != nil {
				t.Fatal(err)
			}
			var env streamEnvelope
			_ = json.Unmarshal(out, &env)
			if !env.OK {
				t.Fatalf("envelope %+v", env.Error)
			}
			if msg := waitClosed(t, s); msg != "" {
				t.Fatal(msg)
			}
			var sent kiroPayload
			if err := json.Unmarshal(sentBody, &sent); err != nil {
				t.Fatal(err)
			}
			all := strings.Join(s.emitted, "")
			if !strings.Contains(all, `"model":"`+tc.wantResponse+`"`) {
				t.Fatalf("stream is missing response model %q: %s", tc.wantResponse, all)
			}
			if got := sent.ConversationState.CurrentMessage.UserInputMessage.ModelID; got != tc.wantUpstream {
				t.Fatalf("upstream model = %q, want %q", got, tc.wantUpstream)
			}
		})
	}
}
