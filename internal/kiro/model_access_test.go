package kiro

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const accessDeniedMetadata = `{"stopReason":"CONTENT_FILTERED","stopDetails":{"refusal":{"explanation":"Your access to this model is restricted."}}}`

func accessRequest(model string) executorRPC {
	return execRequest(strings.Replace(pingRequest, "auto", model, 1))
}

func accessCall(t *testing.T, req executorRPC) pluginabi.Envelope {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	out, err := handleExecute(raw)
	if err != nil {
		t.Fatal(err)
	}
	var env pluginabi.Envelope
	if err := json.Unmarshal(out, &env); err != nil {
		t.Fatal(err)
	}
	return env
}

func assertAccessCooldown(t *testing.T, env pluginabi.Envelope, seconds int) {
	t.Helper()
	e := env.Error
	if env.OK || e == nil || e.Code != pluginabi.ErrorCodeModelNotFound || e.HTTPStatus != 404 || e.CredentialScoped || e.RetryAfterSeconds != seconds {
		t.Fatalf("expected model-only cooldown for %ds, got ok=%v error=%+v", seconds, env.OK, e)
	}
}

func TestModelAccessCooldown(t *testing.T) {
	for _, mode := range []string{"buffered", "stream"} {
		t.Run(mode, func(t *testing.T) {
			req := accessRequest("claude-opus-5-5-thinking")
			alias := accessRequest("claude-opus-5.5")
			denied := eventFrame("metadataEvent", accessDeniedMetadata)
			calls := stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				return &hostapi.HTTPResponse{StatusCode: 200, Body: denied}, nil
			})
			s := stubStream(t, &streamStub{status: 200, reads: []hostapi.StreamChunk{{Payload: eventFrame("messageMetadataEvent", accessDeniedMetadata), Done: true}}})
			clock := newFakeClock().install(t)
			start := clock.now
			if mode == "stream" {
				if !streamCall(t, string(req.Payload)).OK || waitClosed(t, s) != "" || !strings.Contains(strings.Join(s.emitted, ""), `"refusal"`) {
					t.Fatal("first stream should preserve refusal")
				}
			} else {
				first := accessCall(t, req)
				var resp pluginapi.ExecutorResponse
				if !first.OK || json.Unmarshal(first.Result, &resp) != nil || !strings.Contains(string(resp.Payload), `"stop_reason":"refusal"`) {
					t.Fatal("first response should preserve refusal")
				}
			}
			if len(*calls)+len(s.ended) != 1 {
				t.Fatal("unexpected replay")
			}
			denied = eventFrame("assistantResponseEvent", `{"content":"ok"}`)
			assertAccessCooldown(t, accessCall(t, alias), 900)
			blocked := streamCall(t, string(alias.Payload))
			if blocked.OK {
				waitClosed(t, s)
				t.Fatal("opened blocked stream")
			}
			if blocked.Error.HTTPStatus != 404 || len(*calls)+len(s.ended) != 1 || len(clock.slept) != 0 {
				t.Fatal("blocked request reserved a slot or contacted Kiro")
			}
			other := alias
			other.AuthID = "other.json"
			if !accessCall(t, other).OK || !accessCall(t, accessRequest("claude-sonnet-5-5")).OK {
				t.Fatal("unrelated credential or model blocked")
			}
			clock.now = start.Add(15*time.Minute - time.Millisecond)
			assertAccessCooldown(t, accessCall(t, req), 1)
			clock.now = start.Add(15 * time.Minute)
			if !accessCall(t, req).OK || len(*calls)+len(s.ended) != 4 {
				t.Fatal("model did not recover on expiry")
			}
		})
	}
}

func TestModelAccessSignals(t *testing.T) {
	for _, tc := range []struct {
		name, metadata    string
		disabled, blocked bool
	}{
		{"no period", strings.Replace(accessDeniedMetadata, "restricted.", "restricted", 1), false, true},
		{"ordinary refusal", strings.Replace(accessDeniedMetadata, "Your access to this model is restricted.", "Policy refusal", 1), false, false},
		{"different message", strings.Replace(accessDeniedMetadata, "restricted.", "restricted only in this request.", 1), false, false},
		{"unrelated reason", strings.Replace(accessDeniedMetadata, "CONTENT_FILTERED", "END_TURN", 1), false, false},
		{"unrecognized detail", `{"stopReason":"CONTENT_FILTERED","stopDetails":{"refusal":"unrecognized"}}`, false, false},
		{"opt out", accessDeniedMetadata, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				return &hostapi.HTTPResponse{StatusCode: 200, Body: kiroBody(
					eventFrame("assistantResponseEvent", `{"content":"Your access to this model is restricted."}`),
					eventFrame("metadataEvent", tc.metadata),
					eventFrame("messageMetadataEvent", `{"tokenUsage":{"outputTokens":3}}`))}, nil
			})
			newFakeClock().install(t)
			req := accessRequest("claude-opus-5.5")
			if tc.disabled {
				req.StorageJSON = []byte(strings.Replace(kiroRsSocial, `{`, `{"disable_cooling":true,`, 1))
			}
			if !accessCall(t, req).OK {
				t.Fatal("unexpected initial failure")
			}
			next := accessCall(t, accessRequest("claude-opus-5-5"))
			if tc.blocked {
				assertAccessCooldown(t, next, 900)
			} else if !next.OK || len(*calls) != 2 {
				t.Fatal("false model cooldown")
			}
		})
	}
}
