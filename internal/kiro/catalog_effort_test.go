package kiro

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestCatalogEffortRegistrationAndExecution(t *testing.T) {
	stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		return ok(`{"models":[
			{"modelId":"claude-sonnet-5.5","additionalModelRequestFieldsSchema":{"properties":{"output_config":{"properties":{"effort":{"enum":["medium","low",null,"medium","bad value",1]}}}}}},
			{"modelId":"claude-sonnet-4.6","additionalModelRequestFieldsSchema":{"properties":{"output_config":{"properties":{"effort":{"enum":["high","xhigh"]}}}}}},
			{"modelId":"claude-new","additionalModelRequestFieldsSchema":{"properties":{"output_config":{"properties":{"effort":{"enum":["medium","high"]}}}}}},
			{"modelId":"claude-opus-4.7","additionalModelRequestFieldsSchema":"unexpected"},
			{"modelId":"gpt-5.6-sol","additionalModelRequestFieldsSchema":null}
		]}`)
	})
	cfg := config.Get()
	catalog, err := fetchModelCatalog(socialCred, cfg, "cb")
	if err != nil {
		t.Fatal(err)
	}
	storage, err := mergeCredential(withCatalog(nil, catalog, time.Now(), cfg), socialCred)
	if err != nil {
		t.Fatal(err)
	}
	req := authModelRPC{AuthModelRequest: pluginapi.AuthModelRequest{StorageJSON: storage}}
	resp := callHandler[pluginapi.ModelResponse](t, pluginabi.MethodModelForAuth, req)
	if len(resp.Models) != 5 {
		t.Fatalf("lost models during registration: %v", resp.Models)
	}
	first := resp.Models[0].Thinking
	if first == nil || !slices.Equal(first.Levels, []string{"medium", "low"}) {
		t.Errorf("unexpected advertised levels: %+v", first)
	}
	if old := resp.Models[3].Thinking; old == nil || old.Max == 0 || len(old.Levels) > 0 {
		t.Errorf("malformed schema changed static capabilities: %+v", old)
	}
	if resp.Models[4].Thinking != nil {
		t.Error("GPT should keep its own reasoning protocol")
	}
	for _, tc := range []struct{ model, params, want string }{
		{"claude-sonnet-5-5", `"output_config":{"effort":"max"}`, "medium"},
		{"claude-sonnet-5.5-thinking", `"thinking":{"type":"enabled","budget_tokens":2000}`, "low"},
		{"claude-sonnet-5.5-thinking", `"thinking":{"type":"disabled"},"output_config":{"effort":"high"}`, ""},
		{"claude-sonnet-5.5", `"stream":true`, ""},
		{"claude-sonnet-4.6", `"output_config":{"effort":"x-high"}`, "xhigh"},
		{"claude-new", `"thinking":{"type":"adaptive"},"output_config":{"effort":"low"}`, "medium"},
		{"claude-opus-4.7", `"output_config":{"effort":"max"}`, "max"},
	} {
		t.Run(tc.model+tc.want, func(t *testing.T) {
			assertCatalogEffort(t, storage, tc.model, tc.params, tc.want)
		})
	}
	// A second account without a schema and a catalogue from another domain
	// must both fall back to the model's original rules.
	const params = `"output_config":{"effort":"max"}`
	assertCatalogEffort(t, []byte(kiroRsSocial), "claude-sonnet-5.5", params, "max")
	other := cfg
	other.APIDomain = "amazonaws"
	if cfg.EffectiveAPIDomain() == "amazonaws" {
		other.APIDomain = "kiro"
	}
	stale, err := mergeCredential(withCatalog(nil, catalog, time.Now(), other), socialCred)
	if err != nil {
		t.Fatal(err)
	}
	assertCatalogEffort(t, stale, "claude-sonnet-5.5", params, "max")
}

func assertCatalogEffort(t *testing.T, storage []byte, model, params, want string) {
	t.Helper()
	req := execRequest(fmt.Sprintf(`{"model":%q,%s,"messages":[{"role":"user","content":"hi"}]}`, model, params))
	req.StorageJSON = storage
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _, conv, failure, err := prepareExecution(raw)
	if err != nil || failure != nil {
		t.Fatalf("prepare: %v %s", err, failure)
	}
	fields := conv.Payload.AdditionalModelRequestFields
	if want == "" {
		if fields != nil {
			t.Error("native reasoning was not requested")
		}
	} else if fields == nil || fields.OutputConfig == nil || fields.OutputConfig.Effort != want {
		got, _ := json.Marshal(fields)
		t.Errorf("expected effort %q, got %s", want, got)
	}
	if len(conv.Payload.ConversationState.History) != 0 {
		t.Error("unexpected thinking prompt")
	}
}
