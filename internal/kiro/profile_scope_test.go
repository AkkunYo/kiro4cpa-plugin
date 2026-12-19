package kiro

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const selectedProfile = "arn:aws:codewhisperer:eu-central-1:123456789012:profile/Selected"

func TestEnterpriseManagementNeverFallsBackToDefault(t *testing.T) {
	for _, tc := range []struct {
		name, method, provider string
		status                 int
	}{
		{"enterprise", AuthMethodIDC, ProviderEnterprise, 400},
		{"enterprise forbidden", AuthMethodIDC, "enterprise", 403},
		{"external", AuthMethodExternalIDP, ProviderAzureAD, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := idcLogin
			c.AuthMethod, c.Provider, c.ProfileArn = tc.method, tc.provider, selectedProfile
			seen := stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				u, err := url.Parse(r.URL)
				if err != nil {
					t.Fatal(err)
				}
				if u.Query().Get("profileArn") != selectedProfile {
					if u.Path == "/getUsageLimits" {
						return ok(usageLimitsBody)
					}
					return ok(`{"models":[{"modelId":"wrong-account"}]}`)
				}
				return &hostapi.HTTPResponse{StatusCode: tc.status, Body: []byte(`{"message":"Invalid profileArn."}`)}, nil
			})
			if _, err := fetchUsageLimits(c, config.Get(), "quota"); err == nil {
				t.Error("served default quota after profile rejection")
			}
			if _, err := fetchModelCatalog(c, config.Get(), "models"); err == nil {
				t.Error("served default models after profile rejection")
			}
			if len(*seen) != 2 {
				t.Fatalf("got %d requests, want one per operation", len(*seen))
			}
			for _, r := range *seen {
				if !strings.HasPrefix(r.URL, "https://management.eu-central-1.kiro.dev/") {
					t.Error("used login region instead of profile region")
				}
			}
		})
	}
}

func TestEnterpriseCatalogRemainsBoundToProfile(t *testing.T) {
	c := idcLogin
	c.Provider, c.ProfileArn = ProviderEnterprise, selectedProfile
	raw, _ := json.Marshal(c)
	status := 200
	stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		if strings.HasSuffix(r.URL, "/token") {
			return ok(`{"accessToken":"new","refreshToken":"rotated","expiresIn":3600}`)
		}
		if status != 200 {
			return &hostapi.HTTPResponse{StatusCode: status, Body: []byte(`{"message":"Invalid profileArn."}`)}, nil
		}
		u, _ := url.Parse(r.URL)
		if u.Query().Get("nextToken") == "" {
			return ok(`{"models":[],"nextToken":"page2"}`)
		}
		return ok(`{"models":[{"modelId":"chosen"}]}`)
	})
	refresh := func(id string, b []byte) []byte {
		req := pluginapi.AuthRefreshRequest{AuthID: id, StorageJSON: b}
		got := callHandler[pluginapi.AuthRefreshResponse](t, pluginabi.MethodAuthRefresh, req)
		var stored Credential
		if json.Unmarshal(got.Auth.StorageJSON, &stored) != nil || stored.RefreshToken != "rotated" || stored.ProfileArn != selectedProfile {
			t.Fatal("lost token or scope")
		}
		return got.Auth.StorageJSON
	}
	check := func(label string, b []byte, valid bool) {
		m := callHandler[pluginapi.ModelResponse](t, pluginabi.MethodModelForAuth, pluginapi.AuthModelRequest{StorageJSON: b})
		if valid && (len(m.Models) != 1 || m.Models[0].ID != "chosen") || !valid && len(m.Models) != 0 {
			t.Errorf("%s: advertised %d models, valid=%v", label, len(m.Models), valid)
		}
	}
	cache := refresh("first", raw)
	check("same", cache, true)
	fields, _ := decodeFields(cache)
	fields["profileArn"] = selectedProfile + "2"
	other, _ := json.Marshal(fields)
	check("changed", other, false)
	status = 503
	check("outage", refresh("unavailable", cache), true)
	status = 400
	check("rejected", refresh("rejected", cache), false)
}
