package kiro

import (
	"strings"
	"testing"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
)

func TestModelListVersionRejectionStopsAtFirstRegion(t *testing.T) {
	cfg := config.Get()
	cfg.ClientVersion = "7.1.2"
	seen := stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		for _, name := range []string{"x-amz-user-agent", "user-agent"} {
			if !strings.Contains(r.Headers[name][0], "KiroIDE-7.1.2-") {
				t.Fatalf("wrong %s: %s", name, r.Headers[name])
			}
		}
		return &hostapi.HTTPResponse{StatusCode: 403, Body: []byte(`{"reason":"FEATURE_NOT_SUPPORTED"}`)}, nil
	})
	_, err := fetchModelCatalog(idcLogin, cfg, "cb")
	if err == nil || !strings.Contains(err.Error(), cfg.ClientVersion) || len(*seen) != 1 || isAccountBlocked(err) {
		t.Fatalf("requests=%d err=%v", len(*seen), err)
	}
}

func TestUsageVersionRetryPreservesEndpointAndStops(t *testing.T) {
	for _, tc := range []struct {
		name, effective   string
		success, identity bool
		want              int
	}{
		{"quota", "7.1.2", true, false, 2},
		{"identity", "7.1.2", true, true, 2},
		{"both_versions_retired", "7.1.2", false, false, 2},
		{"same_version", usageAPIClientVersion, false, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Get()
			cfg.ClientVersion = tc.effective
			seen := stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
				if tc.success && strings.Contains(r.Headers["user-agent"][0], "KiroIDE-"+tc.effective+"-") {
					return ok(`{"userInfo":{"userId":"fixture"},"usageBreakdownList":[]}`)
				}
				return &hostapi.HTTPResponse{StatusCode: 403, Body: []byte("This version of Kiro is no longer supported.")}, nil
			})
			if tc.identity {
				if got := resolveAccountIdentity(idcLogin, cfg, time.Now()); got.UserID != "fixture" {
					t.Fatalf("identity lookup failed: %q", got.UserID)
				}
			} else {
				_, err := fetchUsageLimits(idcLogin, cfg, "cb")
				if (err == nil) != tc.success || (err != nil && !strings.Contains(err.Error(), "FEATURE_NOT_SUPPORTED")) {
					t.Fatalf("unexpected outcome: %v", err)
				}
			}
			if len(*seen) != tc.want {
				t.Fatalf("got %d requests, want %d", len(*seen), tc.want)
			}
			for i, r := range *seen {
				want := usageAPIClientVersion
				if i > 0 {
					want = tc.effective
				}
				if r.URL != (*seen)[0].URL || !strings.Contains(r.Headers["x-amz-user-agent"][0], "KiroIDE-"+want+"-") {
					t.Fatalf("unexpected request %d to %s, UA %s", i, r.URL, r.Headers["x-amz-user-agent"])
				}
			}
		})
	}
}
