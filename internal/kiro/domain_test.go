package kiro

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/models"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestDomainRoutingAndRegionalFallback(t *testing.T) {
	for _, domain := range []string{"kiro", "amazonaws"} {
		for _, region := range []string{"us-east-1", "eu-central-1"} {
			t.Run(domain+"/"+region, func(t *testing.T) {
				cfg := config.Get()
				cfg.APIDomain = domain
				c := idcLogin
				c.AuthRegion, c.APIRegion = region, region
				c.ProfileArn = "arn:aws:codewhisperer:" + region + ":123456789012:profile/keep"
				runtimeHost, managementHost := "runtime."+region+".kiro.dev", "management."+region+".kiro.dev"
				prefix, suffix := "management.", ".kiro.dev"
				if domain == "amazonaws" {
					runtimeHost, managementHost = "q."+region+".amazonaws.com", "q."+region+".amazonaws.com"
					prefix, suffix = "q.", ".amazonaws.com"
				}
				endpoint, err := generateURL(c, cfg)
				if err != nil || endpoint != "https://"+runtimeHost+"/generateAssistantResponse" {
					t.Fatalf("runtime URL=%q err=%v", endpoint, err)
				}
				seen := stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
					u, err := url.Parse(r.URL)
					if err != nil || !strings.HasPrefix(u.Host, prefix) || !strings.HasSuffix(u.Host, suffix) {
						t.Fatalf("cross-domain request %s: %v", r.URL, err)
					}
					if r.Headers["Authorization"][0] != "Bearer at" {
						t.Fatal("bearer token lost")
					}
					if arn := u.Query().Get("profileArn"); arn != "" && arn != c.ProfileArn {
						t.Fatalf("profile changed: %q", arn)
					}
					if u.Host == managementHost {
						return &hostapi.HTTPResponse{StatusCode: 403, Body: []byte("Forbidden")}, nil
					}
					if u.Path == "/ListAvailableModels" {
						if u.Query().Get("nextToken") == "" {
							return ok(`{"models":null,"nextToken":"page/2"}`)
						}
						return ok(`{"models":[{"modelId":"auto"}]}`)
					}
					return ok(`{"userInfo":{"email":"fixture@example.test","userId":"id"},"usageBreakdownList":null}`)
				})
				catalog, err := fetchModelCatalog(c, cfg, "cb-domain")
				if err != nil || len(catalog) != 1 || catalog[0].ModelID != "auto" {
					t.Fatalf("catalog=%v err=%v", catalog, err)
				}
				if _, err = fetchUsageLimits(c, cfg, "cb-domain"); err != nil {
					t.Fatal(err)
				}
				identity := resolveAccountIdentity(c, cfg, time.Now())
				if identity.UserID != "id" || identity.ProfileArn != c.ProfileArn {
					t.Fatalf("identity=%+v", identity)
				}
				if len(*seen) != 9 { // model fallback + pagination, quota fallback, identity fallback
					t.Fatalf("unexpected request count %d", len(*seen))
				}
			})
		}
	}
}

func TestDomainSwitchRejectsOldAndInflightCatalogues(t *testing.T) {
	t.Cleanup(func() { _ = config.UpdateFromYAML([]byte("{}")) })
	set := func(domain string) {
		t.Helper()
		if err := config.UpdateFromYAML([]byte("api_domain: " + domain)); err != nil {
			t.Fatal(err)
		}
	}
	set("amazonaws")
	oldConfig := config.Get()
	oldFields := map[string]any{catalogKey: map[string]any{"models": []models.UpstreamModel{{ModelID: "legacy-only"}}}}
	if _, valid := catalogFrom(oldFields); !valid {
		t.Fatal("legacy catalogue should still work on the old domain")
	}
	set("kiro")
	if _, valid := catalogFrom(oldFields); valid {
		t.Fatal("legacy catalogue leaked into the new domain")
	}
	storage, _ := mergeCredential(oldFields, socialCred)
	started := time.Now()
	parsed := callHandler[pluginapi.AuthParseResponse](t, pluginabi.MethodAuthParse, pluginapi.AuthParseRequest{
		Provider: models.ProviderName, RawJSON: storage,
	})
	if parsed.Auth.NextRefreshAfter.Before(started) || parsed.Auth.NextRefreshAfter.After(time.Now()) {
		t.Fatal("domain mismatch must schedule catalogue refresh immediately")
	}
	// A response finishes on the old domain after the config has switched.
	late := withCatalog(oldFields, []models.UpstreamModel{{ModelID: "late-old"}}, time.Now(), oldConfig)
	if _, valid := catalogFrom(late); valid {
		t.Fatal("late response was incorrectly labelled with the new domain")
	}
	fresh := withCatalog(late, []models.UpstreamModel{{ModelID: "fresh-new"}}, time.Now(), config.Get())
	if catalog, valid := catalogFrom(fresh); !valid || catalog[0].ModelID != "fresh-new" {
		t.Fatal("new domain catalogue missing")
	}
	set("amazonaws")
	if _, valid := catalogFrom(fresh); valid {
		t.Fatal("new domain catalogue leaked into rollback")
	}
	if _, valid := catalogFrom(late); !valid {
		t.Fatal("old domain catalogue cannot be used after rollback")
	}
	// Reading a mismatched catalogue must not erase credentials or history.
	before, _ := json.Marshal(fresh)
	_, _ = catalogFrom(fresh)
	after, _ := json.Marshal(fresh)
	if string(before) != string(after) {
		t.Fatal("catalogue read mutated storage")
	}
}

func TestRefreshCompletingAfterDomainSwitch(t *testing.T) {
	for _, status := range []int{200, 403} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			t.Cleanup(func() { _ = config.UpdateFromYAML([]byte("{}")) })
			if err := config.UpdateFromYAML([]byte("api_domain: amazonaws")); err != nil {
				t.Fatal(err)
			}
			stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				if strings.Contains(r.URL, "/refreshToken") {
					return ok(`{"accessToken":"new-token","expiresIn":3600}`)
				}
				if !strings.HasPrefix(r.URL, "https://q.") {
					t.Fatalf("an in-flight refresh changed domain: %s", r.URL)
				}
				// Reconfigure while the old-domain HTTP request is outstanding.
				if err := config.UpdateFromYAML([]byte("api_domain: kiro")); err != nil {
					t.Fatal(err)
				}
				if status == 403 {
					return &hostapi.HTTPResponse{StatusCode: status, Body: []byte("your account is suspended; we locked your account")}, nil
				}
				return ok(`{"models":[{"modelId":"old-domain-model"}]}`)
			})
			resp := callHandler[pluginapi.AuthRefreshResponse](t, pluginabi.MethodAuthRefresh,
				authRefreshRPC{AuthRefreshRequest: pluginapi.AuthRefreshRequest{StorageJSON: []byte(kiroRsSocial)}})
			if resp.Auth.Disabled {
				t.Fatal("old-domain rejection disabled an account after the switch")
			}
			cred, fields, err := decodeCredential(resp.Auth.StorageJSON)
			if err != nil || cred.AccessToken != "new-token" {
				t.Fatalf("refreshed credential lost: %v", err)
			}
			if _, valid := catalogFrom(fields); valid {
				t.Fatal("old-domain response was accepted as a new-domain catalogue")
			}
		})
	}
}
