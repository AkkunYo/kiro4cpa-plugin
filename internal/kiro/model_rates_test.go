package kiro

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestModelRatesSurviveRegistration(t *testing.T) {
	stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		return ok(`{"models":[
   {"modelId":"auto","modelName":"Auto","description":"Automatic","rateMultiplier":1.3,"rateUnit":"Credit"},
   {"modelId":"zero","rateMultiplier":0,"rateUnit":"Credit"},
   {"modelId":"unknown","description":"Unknown"},
   {"modelId":"bad","description":"Bad","rateMultiplier":"invalid","rateUnit":"foo\nbad"},
   {"modelId":"negative","rateMultiplier":-2},
   {"modelId":"rate-only","rateMultiplier":0.5}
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
	var stored struct {
		Catalog struct {
			Models []struct {
				RateMultiplier *float64
				RateUnit       string
			}
		} `json:"kiro4cpa_models"`
	}
	if err = json.Unmarshal(storage, &stored); err != nil {
		t.Fatal(err)
	}
	rates := stored.Catalog.Models
	if len(rates) != 6 {
		t.Fatal("lost models")
	}
	if rates[0].RateMultiplier == nil || *rates[0].RateMultiplier != 1.3 || rates[0].RateUnit != "Credit" || rates[1].RateMultiplier == nil || *rates[1].RateMultiplier != 0 {
		t.Error("missing rate or explicit zero")
	}
	if rates[2].RateMultiplier != nil || rates[3].RateMultiplier != nil || rates[3].RateUnit != "" || rates[4].RateMultiplier != nil {
		t.Error("stored malformed rate")
	}
	m := callHandler[pluginapi.ModelResponse](t, pluginabi.MethodModelForAuth, pluginapi.AuthModelRequest{StorageJSON: storage}).Models
	if len(m) != 6 || m[0].ID != "auto" || m[0].DisplayName != "Auto" || !strings.Contains(m[0].Description, "Automatic") || !strings.Contains(m[0].Description, "1.3× Credit") || m[1].Description != "0× Credit" || m[2].Description != "Unknown" || m[3].Description != "Bad" || m[5].Description != "0.5×" {
		t.Error("model descriptions did not preserve rates and upstream names")
	}
}
