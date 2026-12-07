package kiro

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestEnterpriseLoginPersistsDiscoveredProfile(t *testing.T) {
	const arn = "arn:aws:codewhisperer:eu-central-1:123456789012:profile/TEST"
	for _, method := range []string{"device-idc", "import-idc"} {
		t.Run(method, func(t *testing.T) {
			c := idcLogin
			c.Provider, c.StartURL = ProviderEnterprise, "https://d-test.awsapps.com/start"
			s, _ := createLoginSession(time.Minute)
			updateLoginSession(s.State, func(s *LoginSession) { s.Method = method })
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
		})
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
			result := buildLoginSuccessResponse(c, "test")
			if result.Status != pluginapi.AuthLoginStatusError {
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
	got, err := resolveEnterpriseProfile(c, config.Get())
	if err != nil || got.ProfileArn != arn || calls != 3 {
		t.Fatalf("pagination failed: %v, calls=%d", err, calls)
	}
	for _, skip := range []Credential{got, idcLogin, {AuthMethod: AuthMethodSocial}, {AuthMethod: AuthMethodAPIKey}} {
		if _, err := resolveEnterpriseProfile(skip, config.Get()); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 {
		t.Fatal("existing profile or non-enterprise login triggered discovery")
	}
}

// Opt-in read-only integration: never refreshes, saves credentials, or invokes inference.
func TestLiveEnterpriseProfileDiscovery(t *testing.T) {
	path := os.Getenv("KIRO_PROFILE_TEST_CREDENTIAL")
	if path == "" {
		t.Skip("set KIRO_PROFILE_TEST_CREDENTIAL for read-only live discovery")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("cannot read test credential")
	}
	var c Credential
	if json.Unmarshal(raw, &c) != nil || c.ProfileArn == "" {
		t.Fatal("test requires an existing enterprise profile")
	}
	// Exercise production discovery with real HTTPS; only read-only AWS calls are allowed.
	original := hostHTTPDo
	t.Cleanup(func() { hostHTTPDo = original })
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	hostHTTPDo = func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		u, err := url.Parse(r.URL)
		if err != nil || u.Scheme != "https" || (u.Host != "management.us-east-1.kiro.dev" && u.Host != "management.eu-central-1.kiro.dev") || (u.Path != "/listAvailableProfiles" && u.Path != "/getUsageLimits") {
			return nil, fmt.Errorf("unexpected live test endpoint")
		}
		req, err := http.NewRequest(r.Method, r.URL, bytes.NewReader(r.Body))
		if err != nil {
			return nil, err
		}
		req.Header = http.Header(r.Headers)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return &hostapi.HTTPResponse{StatusCode: resp.StatusCode, Body: body}, err
	}
	expected := c.ProfileArn
	c.ProfileArn = ""
	result := buildLoginSuccessResponse(c, "read-only-profile-check")
	if result.Status != pluginapi.AuthLoginStatusSuccess {
		t.Fatal("live discovery login preparation failed")
	}
	var stored Credential
	if json.Unmarshal(result.Auth.StorageJSON, &stored) != nil || stored.ProfileArn != expected {
		t.Fatal("live discovery did not recover the known profile")
	}
	if _, err := fetchUsageLimits(stored, config.Get(), ""); err != nil {
		t.Fatal("live quota with automatically discovered profile failed")
	}
}
