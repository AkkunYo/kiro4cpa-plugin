package kiro

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestEnterpriseLoginPersistsDiscoveredProfile(t *testing.T) {
	const arn = "arn:aws:codewhisperer:eu-central-1:123456789012:profile/TEST"

	c := idcLogin
	c.Provider, c.StartURL = ProviderEnterprise, "https://d-test.awsapps.com/start"
	s, _ := createLoginSession(time.Minute)
	updateLoginSession(s.State, func(s *LoginSession) { s.Method = "device-idc" })
	completeLoginSession(s.State, &c, "done")
	calls := 0
	stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		calls++
		if strings.HasSuffix(r.URL, "/listAvailableProfiles") {
			if r.Method != http.MethodPost || r.Headers["Authorization"][0] != "Bearer at" {
				t.Fatal("incorrect discovery request")
			}
			if strings.Contains(r.URL, "us-east-1") {
				return ok(`{"profiles":[]}`)
			}
			return ok(`{"profiles":[{"arn":"` + arn + `"}]}`)
		}
		if !strings.Contains(r.URL, "profileArn=") {
			return &hostapi.HTTPResponse{StatusCode: 400, Body: []byte(`{"message":"Invalid profileArn."}`)}, nil
		}
		return ok(`{"userInfo":{"email":"test@example.com","userId":"test"}}`)
	})
	result := buildLoginSuccessResponse(c, s.State)
	if result.Status != pluginapi.AuthLoginStatusSuccess {
		t.Fatalf("login: %s", result.Message)
	}
	var stored Credential
	if err := json.Unmarshal(result.Auth.StorageJSON, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.ProfileArn != arn || stored.AuthRegion != "us-east-1" {
		t.Fatal("login did not persist discovered profile independently of auth region")
	}
	before := calls
	cached, _ := getLoginSession(s.State)
	buildLoginSuccessResponse(*cached.Completed, s.State)
	if calls != before {
		t.Fatal("repeated poll rediscovered profile")
	}
	refreshed, err := applyRefresh(stored, []byte(`{"accessToken":"new","refreshToken":"rotated"}`), time.Now())
	if err != nil || refreshed.ProfileArn != arn {
		t.Fatal("refresh lost profile")
	}
}

func TestEnterpriseProfileDiscoveryFailures(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"none", `{"profiles":[]}`, 200},
		{"multiple", `{"profiles":[{"arn":"arn:aws:codewhisperer:us-east-1:123456789012:profile/A"},{"arn":"arn:aws:codewhisperer:us-east-1:123456789012:profile/B"}]}`, 200},
		{"malformed", `{`, 200},
		{"invalid ARN", `{"profiles":[{"arn":"arn:aws:codewhisperer:evil.example:123456789012:profile/A"}]}`, 200},
		{"http error", `{}`, 403},
		{"pagination loop", `{"profiles":[],"nextToken":"same"}`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := idcLogin
			c.Provider = ProviderEnterprise
			stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				if tc.name == "multiple" && strings.Contains(r.URL, "eu-central-1") {
					return ok(`{"profiles":[]}`)
				}
				return &hostapi.HTTPResponse{StatusCode: tc.status, Body: []byte(tc.body)}, nil
			})
			state := newSession(t)
			completeLoginSession(state, &c, "done")
			result := buildLoginSuccessResponse(c, state)
			_, data := callRoute(t, http.MethodGet, routeStatus, nil, url.Values{"state": {state}})
			if result.Status != pluginapi.AuthLoginStatusError || data["status"] != "error" || data["error"] != result.Message {
				t.Fatal("invalid discovery reported login success")
			}
		})
	}
}

func TestProfileDiscoveryPaginationAndSkips(t *testing.T) {
	const arn = "arn:aws:codewhisperer:us-east-1:123456789012:profile/A"
	calls := 0
	stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		calls++
		if strings.Contains(r.URL, "eu-central-1") {
			return ok(`{"profiles":[]}`)
		}
		if string(r.Body) == `{}` {
			return ok(`{"profiles":[],"nextToken":"next"}`)
		}
		if string(r.Body) != `{"nextToken":"next"}` {
			t.Fatal("missing page token")
		}
		return ok(`{"profiles":[{"arn":"` + arn + `"}]}`)
	})
	c := idcLogin
	c.Provider = ProviderEnterprise
	got, err := resolveEnterpriseProfile(c, config.Get(), "")
	if err != nil || got.ProfileArn != arn || calls != 3 {
		t.Fatalf("pagination failed: %v, calls=%d", err, calls)
	}
	for _, skip := range []Credential{got, idcLogin, {AuthMethod: AuthMethodSocial}, {AuthMethod: AuthMethodAPIKey}} {
		if _, err := resolveEnterpriseProfile(skip, config.Get(), ""); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 {
		t.Fatal("existing profile or non-enterprise login triggered discovery")
	}
}

func TestEnterpriseImportRoute(t *testing.T) {
	const arn = "arn:aws:codewhisperer:us-east-1:123456789012:profile/A"
	for _, tc := range []struct {
		name, explicit, validation string
		wantPages                  int
	}{
		{"discovered", "", "valid", 2},
		{"specified", arn, "valid", 0},
		{"bad ARN", "invalid", "", 0},
		{"builder placeholder", builderIDPlaceholderARN, "", 0},
		{"social placeholder", socialPlaceholderARN, "", 0},
		{"partial result", "", "unverified", 3},
		{"ambiguous", "", "unverified", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newSession(t)
			grants, pages := 0, 0
			stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				switch {
				case strings.HasSuffix(r.URL, "/token"):
					grants++
					return ok(`{"accessToken":"at","refreshToken":"rotated"}`)
				case strings.HasSuffix(r.URL, "/listAvailableProfiles"):
					pages++
					if strings.Contains(r.URL, "us-east-1") {
						return ok(`{"profiles":[{"arn":"` + arn + `"}]}`)
					}
					switch tc.name {
					case "partial result":
						return &hostapi.HTTPResponse{StatusCode: 503, Body: []byte("private upstream detail")}, nil
					case "ambiguous":
						return ok(`{"profiles":[{"arn":"arn:aws:codewhisperer:eu-central-1:123456789012:profile/B"}]}`)
					}
					return ok(`{"profiles":[]}`)
				case strings.Contains(r.URL, "/getUsageLimits?") && strings.Contains(r.URL, "profileArn="+url.QueryEscape(arn)):
					return ok(`{"userInfo":{"email":"user@example.com"}}`)
				default:
					t.Fatal("unexpected import request")
					return nil, nil
				}
			})
			status, body := callRoute(t, http.MethodPost, routeImport, map[string]string{
				"state": state, "method": "enterprise", "refreshToken": "rt", "clientId": "id", "clientSecret": "secret", "region": "us-east-1", "profileArn": tc.explicit,
			}, nil)
			if tc.validation == "" {
				if status != http.StatusBadRequest || grants != 0 || pages != 0 {
					t.Fatal("invalid explicit ARN consumed a grant")
				}
				return
			}
			if status != http.StatusOK || body["validation"] != tc.validation {
				t.Fatalf("unexpected response: %d %v", status, body["validation"])
			}
			warning, _ := body["warning"].(string)
			if tc.validation == "unverified" && (warning == "" || strings.Contains(warning, "private upstream detail")) {
				t.Fatal("missing or unsafe warning")
			}
			for i := 0; i < 2; i++ {
				result := callHandler[pluginapi.AuthLoginPollResponse](t, pluginabi.MethodAuthLoginPoll, pluginapi.AuthLoginPollRequest{State: state})
				var stored Credential
				if result.Status != pluginapi.AuthLoginStatusSuccess || json.Unmarshal(result.Auth.StorageJSON, &stored) != nil {
					t.Fatal("did not return credential to CPA")
				}
				if stored.Provider != ProviderEnterprise || stored.RefreshToken != "rotated" || stored.AuthRegion != "us-east-1" {
					t.Fatal("lost enterprise provider, token or region")
				}
				if tc.validation == "valid" && (stored.ProfileArn != arn || stored.Email != "user@example.com") || tc.validation == "unverified" && stored.ProfileArn != "" {
					t.Fatal("unexpected stored profile")
				}
			}
			if grants != 1 || pages != tc.wantPages {
				t.Fatalf("grants=%d pages=%d", grants, pages)
			}
		})
	}
}

func TestEnterpriseRefreshRecoversMissingProfile(t *testing.T) {
	const arn = "arn:aws:codewhisperer:us-east-1:123456789012:profile/A"
	for _, tc := range []struct {
		domain, host string
		outage       bool
	}{
		{"kiro", "management.us-east-1.kiro.dev", false},
		{"amazonaws", "q.us-east-1.amazonaws.com", false},
		{"kiro", "management.us-east-1.kiro.dev", true},
	} {
		t.Run(tc.domain, func(t *testing.T) {
			cfg := config.Get()
			cfg.APIDomain = tc.domain
			grants, retries := 0, 0
			stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				if r.HostCallbackID != "callback" {
					t.Fatal("lost host callback ID")
				}
				switch {
				case strings.HasSuffix(r.URL, "/token"):
					grants++
					return ok(`{"accessToken":"at","refreshToken":"rotated"}`)
				case r.URL == "https://"+tc.host+"/listAvailableProfiles":
					return ok(`{"profiles":[{"arn":"` + arn + `"}]}`)
				case strings.Contains(r.URL, "eu-central-1"):
					retries++
					if retries == 1 || tc.outage {
						return &hostapi.HTTPResponse{StatusCode: 503}, nil
					}
					return ok(`{"profiles":[]}`)
				default:
					t.Fatal("unexpected endpoint")
					return nil, nil
				}
			})
			c := idcLogin
			c.Provider = ProviderEnterprise
			got, err := refreshStoredCredential(c, cfg, "callback", time.Now())
			if err != nil || got.RefreshToken != "rotated" || grants != 1 || retries != 2 {
				t.Fatalf("refresh failed: %v grants=%d attempts=%d", err, grants, retries)
			}
			if tc.outage && got.ProfileArn != "" || !tc.outage && got.ProfileArn != arn {
				t.Fatal("incorrect profile after recovery")
			}
		})
	}
}

func TestEnterpriseImportChecksSelectedProfileBeforeReportingSuccess(t *testing.T) {
	const arn = "arn:aws:codewhisperer:eu-central-1:123456789012:profile/SELECTED"
	for _, tc := range []struct {
		name             string
		status           int
		body, validation string
	}{
		{"rejected", 400, `{"message":"Invalid profileArn.","detail":"private"}`, "invalid"},
		{"forbidden", 403, `{"message":"private"}`, "unverified"},
		{"rate limited", 429, `{"message":"private"}`, "unverified"},
		{"outage", 503, `{"message":"private"}`, "unverified"},
		{"malformed", 200, `{`, "unverified"},
		{"no data", 200, `{}`, "unverified"},
		{"identity", 200, `{"userInfo":{"email":"user@example.com","userId":"test"}}`, "valid"},
		{"no email", 200, `{"usageBreakdownList":[{"resourceType":"CREDIT","usageLimitWithPrecision":50}]}`, "valid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newSession(t)
			grants, checks := 0, 0
			stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				if strings.HasSuffix(r.URL, "/token") {
					grants++
					return ok(`{"accessToken":"test-access","refreshToken":"rotated"}`)
				}
				u, err := url.Parse(r.URL)
				if err != nil || r.Method != http.MethodGet || u.Host != "management.eu-central-1.kiro.dev" || u.Path != "/getUsageLimits" || u.Query().Get("profileArn") != arn || u.Query().Get("isEmailRequired") != "true" {
					t.Fatal("validation must use the selected profile and its own region")
				}
				checks++
				return &hostapi.HTTPResponse{StatusCode: tc.status, Body: []byte(tc.body)}, nil
			})
			status, body := callRoute(t, http.MethodPost, routeImport, map[string]string{
				"state": state, "method": "enterprise", "region": "us-east-1", "profileArn": arn, "clientId": "id", "clientSecret": "secret", "refreshToken": "rt",
			}, nil)
			if status != http.StatusOK || body["validation"] != tc.validation || checks != 1 {
				t.Fatalf("before poll: HTTP %d, validation=%v, checks=%d, want %s and one check", status, body["validation"], checks, tc.validation)
			}
			warning, _ := body["warning"].(string)
			if (warning != "") != (tc.validation != "valid") || strings.Contains(warning, "private") || strings.Contains(warning, arn) {
				t.Fatal("incorrect or unsafe profile warning")
			}
			for i := 0; i < 2; i++ {
				result := callHandler[pluginapi.AuthLoginPollResponse](t, pluginabi.MethodAuthLoginPoll, pluginapi.AuthLoginPollRequest{State: state})
				var stored Credential
				if result.Status != pluginapi.AuthLoginStatusSuccess || json.Unmarshal(result.Auth.StorageJSON, &stored) != nil || stored.RefreshToken != "rotated" || stored.ProfileArn != arn || stored.AuthRegion != "us-east-1" {
					t.Fatal("lost rotated token or changed profile or sign-in region")
				}
				if tc.name == "identity" && (stored.UserID != "test" || stored.Email != "user@example.com") {
					t.Fatal("did not reuse identity from profile check")
				}
			}
			if grants != 1 || checks != 1 {
				t.Fatalf("grants=%d checks=%d", grants, checks)
			}
		})
	}
}

func TestProfileDiscoverySupportsAWSJSONWhenRESTIsUnavailable(t *testing.T) {
	const arn = "arn:aws:codewhisperer:us-east-1:123456789012:profile/A"
	c := idcLogin
	c.Provider = ProviderEnterprise
	cfg := config.Get()
	cfg.APIDomain = "amazonaws"
	rest, pages := 0, 0
	stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		if r.HostCallbackID != "cb" || r.Method != http.MethodPost || r.Headers["Authorization"][0] != "Bearer at" {
			t.Fatal("lost callback or authorization")
		}
		switch r.URL {
		case "https://q.us-east-1.amazonaws.com/listAvailableProfiles":
			rest++
			return &hostapi.HTTPResponse{StatusCode: 404}, nil
		case "https://q.us-east-1.amazonaws.com/":
			pages++
			if r.Headers["Content-Type"][0] != "application/x-amz-json-1.0" || r.Headers["x-amz-target"][0] != "AmazonCodeWhispererService.ListAvailableProfiles" {
				t.Fatal("wrong AWS JSON headers")
			}
			var page struct {
				MaxResults int
				NextToken  string
			}
			if json.Unmarshal(r.Body, &page) != nil || page.MaxResults != 10 {
				t.Fatal("invalid AWS JSON body")
			}
			if pages == 1 && page.NextToken == "" {
				return ok(`{"profiles":[],"nextToken":"next"}`)
			}
			if pages != 2 || page.NextToken != "next" {
				t.Fatal("missing page token")
			}
			return ok(`{"profiles":[{"arn":"` + arn + `"}]}`)
		case "https://q.eu-central-1.amazonaws.com/listAvailableProfiles":
			return ok(`{"profiles":[]}`)
		default:
			t.Fatal("unexpected endpoint or domain change")
			return nil, nil
		}
	})
	got, err := resolveEnterpriseProfile(c, cfg, "cb")
	if err != nil || got.ProfileArn != arn || rest != 1 || pages != 2 {
		t.Fatalf("REST=%d JSON=%d err=%v", rest, pages, err)
	}
}

func TestProfileDiscoveryDoesNotRetryAuthorizationOrRateLimit(t *testing.T) {
	for _, status := range []int{401, 403, 429} {
		c := idcLogin
		c.Provider = ProviderEnterprise
		seen := stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
			return &hostapi.HTTPResponse{StatusCode: status}, nil
		})
		if _, err := resolveEnterpriseProfile(c, config.Get(), ""); err == nil || len(*seen) != 1 {
			t.Fatalf("HTTP %d: %d attempts err=%v", status, len(*seen), err)
		}
	}
}
