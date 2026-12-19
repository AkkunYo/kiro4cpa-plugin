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

func TestEnterpriseQuotaScopeAfterRefresh(t *testing.T) {
	c := idcLogin
	c.ProfileArn, c.Provider = selectedProfile, ProviderEnterprise
	req := quotaRequest()
	req.StorageJSON, _ = json.Marshal(c)
	grants, checks, saves := 0, 0, 0
	previous := hostAuthSave
	t.Cleanup(func() { hostAuthSave = previous })
	hostAuthSave = func(_ string, b []byte) error {
		saves++
		var stored Credential
		if json.Unmarshal(b, &stored) != nil || stored.ProfileArn != selectedProfile || stored.RefreshToken != "rotated" {
			t.Error("lost profile or rotated grant")
		}
		return nil
	}
	stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		u, _ := url.Parse(r.URL)
		if u.Path == "/token" {
			grants++
			if u.Host != "oidc.us-east-1.amazonaws.com" {
				t.Fatal("changed login region")
			}
			return ok(`{"accessToken":"fresh","refreshToken":"rotated","expiresIn":3600}`)
		}
		checks++
		if u.Host != "management.eu-central-1.kiro.dev" || u.Query().Get("profileArn") != selectedProfile {
			t.Fatal("changed quota scope")
		}
		if r.Headers["Authorization"][0] != "Bearer fresh" {
			return &hostapi.HTTPResponse{StatusCode: 403, Body: []byte("The bearer token included in the request is invalid")}, nil
		}
		return ok(usageLimitsBody)
	})
	got := callHandler[pluginapi.QuotaFetchResponse](t, pluginabi.MethodQuotaFetch, req)
	if len(got.Summary) != 2 || grants != 1 || checks != 2 || saves != 1 {
		t.Fatalf("quota summary=%d, grants=%d, checks=%d, saves=%d", len(got.Summary), grants, checks, saves)
	}
}

func TestEnterpriseProfileErrorsThroughHost(t *testing.T) {
	t.Cleanup(func() { _ = config.UpdateFromYAML([]byte("{}")) })
	c := idcLogin
	c.Provider = ProviderEnterprise
	for _, tc := range []struct{ language, phrase string }{{"en", "profile ARN"}, {"zh-CN", "请检查"}, {"zh-TW", "請檢查"}} {
		t.Run(tc.language, func(t *testing.T) {
			if err := config.UpdateFromYAML([]byte("quota_language: " + tc.language)); err != nil {
				t.Fatal(err)
			}
			seen := stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				return &hostapi.HTTPResponse{StatusCode: 400, Body: []byte(`{"message":"Invalid profileArn.","detail":"private"}`)}, nil
			})
			for _, profile := range []string{selectedProfile, builderIDPlaceholderARN, "invalid"} {
				c.ProfileArn = profile
				req := quotaRequest()
				req.StorageJSON, _ = json.Marshal(c)
				raw, _ := json.Marshal(req)
				out, err := HandleMethod(pluginabi.MethodQuotaFetch, raw)
				if err != nil {
					t.Fatal(err)
				}
				env := decodeEnvelope(t, out)
				if env.OK || env.Error == nil || env.Error.HTTPStatus != 400 || !strings.Contains(env.Error.Message, tc.phrase) || strings.Contains(env.Error.Message, "private") || strings.Contains(env.Error.Message, selectedProfile) {
					t.Fatal("expected localized profile rejection without upstream details")
				}
			}
			if len(*seen) != 1 {
				t.Fatal("invalid profile was sent upstream")
			}
		})
	}
}
