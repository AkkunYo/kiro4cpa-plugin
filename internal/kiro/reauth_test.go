package kiro

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestRefreshFailureRequiresExplicitInvalidGrant(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   bool
	}{
		{400, `{"error":"invalid_grant","error_description":"expired"}`, true},
		{400, "invalid_grant\n", true},
		{400, `{"__type":"InvalidGrantException"}`, true},
		{400, `{"error":"invalid_request","error_description":"not invalid_grant"}`, false},
		{400, `{"error":"invalid_grant_type"}`, false},
		{400, "proxy: invalid_grant?", false},
		{429, `{"error":"invalid_grant"}`, false},
		{503, "invalid_grant", false},
	} {
		if got := errors.Is(refreshFailure(tc.status, []byte(tc.body)), ErrInvalidGrant); got != tc.want {
			t.Errorf("%d %s: invalid grant = %t, want %t", tc.status, tc.body, got, tc.want)
		}
	}
}

func rejectedRefresh(t *testing.T, storage string, metadata map[string]any) pluginapi.AuthData {
	t.Helper()
	seen := stubHTTP(t, func(hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		return &hostapi.HTTPResponse{StatusCode: 400, Body: []byte(`{"error":"invalid_grant","error_description":"private-detail"}`)}, nil
	})
	resp := callHandler[pluginapi.AuthRefreshResponse](t, pluginabi.MethodAuthRefresh, authRefreshRPC{AuthRefreshRequest: pluginapi.AuthRefreshRequest{
		AuthID: "reauth.json", StorageJSON: []byte(storage), Metadata: metadata,
	}})
	if len(*seen) != 1 || !resp.Auth.Disabled || resp.Auth.Metadata["disabled"] != true || time.Until(resp.Auth.NextRefreshAfter) < 23*time.Hour {
		t.Fatal("revocation should disable and defer refresh")
	}
	return resp.Auth
}

func TestReauthDisabledCatalogRefreshDelay(t *testing.T) {
	storage := `{"type":"kiro4cpa","refreshToken":"rt","disabled":true,"kiro4cpa_models":{"apiDomain":"kiro","models":[{"modelId":"auto"}]}}`
	if wait := time.Until(parseRequest(t, "kiro4cpa", storage).Auth.NextRefreshAfter); wait < 23*time.Hour {
		t.Fatalf("disabled account with cached models scheduled for refresh in %v", wait)
	}
}

func TestReauthNoteAndRecovery(t *testing.T) {
	t.Cleanup(func() { _ = config.UpdateFromYAML([]byte("{}")) })
	for language, want := range map[string]string{"zh-CN": "重新授权", "zh-TW": "重新授權", "en": "Authorize"} {
		t.Run(language, func(t *testing.T) {
			if err := config.UpdateFromYAML([]byte("quota_language: " + language)); err != nil {
				t.Fatal(err)
			}
			storage := strings.Replace(kiroRsSocial, `{`, `{"kiro4cpa_models":{"apiDomain":"kiro","models":[{"modelId":"auto"}]},`, 1)
			auth := rejectedRefresh(t, storage, nil)
			stored, err := decodeFields(auth.StorageJSON)
			if err != nil {
				t.Fatal(err)
			}
			note, _ := stored["note"].(string)
			if !strings.Contains(note, want) || auth.Metadata["note"] != note || strings.Contains(note, "private-detail") || strings.Contains(string(auth.StorageJSON), "private-detail") {
				t.Fatal("missing or unsafe authorization guidance")
			}
			if stored["disabled"] != true || stored["refreshToken"] != "rt" || stored[catalogKey] == nil || stored["subscriptionTitle"] != "KIRO FREE" {
				t.Fatal("disabled state or credential fields were lost")
			}
			parsed := parseRequest(t, "kiro4cpa", string(auth.StorageJSON))
			if time.Until(parsed.Auth.NextRefreshAfter) < 23*time.Hour {
				t.Fatal("expired catalogue triggered immediate refresh after reload")
			}
			resp, fields := refreshWith(t, string(auth.StorageJSON), func() (*hostapi.HTTPResponse, error) { return ok(`{"models":[{"modelId":"auto"}]}`) })
			if fields["note"] != "" || resp.Auth.Metadata["note"] != "" || !resp.Auth.Disabled || fields["disabled"] != true {
				t.Fatal("recovery must only clear plugin guidance")
			}
		})
	}
}

func TestReauthPreservesCustomNotes(t *testing.T) {
	for _, source := range []string{"file", "metadata"} {
		t.Run(source, func(t *testing.T) {
			storage := kiroRsSocial
			metadata := map[string]any{}
			if source == "file" {
				storage = strings.Replace(storage, `{`, `{"note":"custom",`, 1)
			} else {
				metadata["note"] = "custom"
			}
			auth := rejectedRefresh(t, storage, metadata)
			fields, _ := decodeFields(auth.StorageJSON)
			if fields["note"] != "custom" || auth.Metadata["note"] != "custom" {
				t.Fatal("custom note replaced")
			}
			_, recovered := refreshWith(t, string(auth.StorageJSON), func() (*hostapi.HTTPResponse, error) { return ok(`{"models":[]}`) })
			if recovered["note"] != "custom" {
				t.Fatal("custom note cleared after recovery")
			}
		})
	}
}

func TestReauthMetadataEditDuringRecovery(t *testing.T) {
	auth := rejectedRefresh(t, kiroRsSocial, nil)
	stubHTTP(t, func(r hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
		if strings.Contains(r.URL, "/refreshToken") {
			return ok(`{"accessToken":"new"}`)
		}
		return ok(`{"models":[{"modelId":"auto"}]}`)
	})
	auth.Metadata["note"] = "new user note"
	auth.Metadata["disabled"] = false
	resp := callHandler[pluginapi.AuthRefreshResponse](t, pluginabi.MethodAuthRefresh, authRefreshRPC{AuthRefreshRequest: pluginapi.AuthRefreshRequest{StorageJSON: auth.StorageJSON, Metadata: auth.Metadata}})
	fields, _ := decodeFields(resp.Auth.StorageJSON)
	if resp.Auth.Disabled || fields["disabled"] != false || fields["note"] != "new user note" || resp.Auth.Metadata["note"] != "new user note" {
		t.Fatal("manual update lost on recovery")
	}
}

func TestReauthRequestRefreshRemovesObsoleteHint(t *testing.T) {
	auth := rejectedRefresh(t, kiroRsSocial, nil)
	old := hostAuthSave
	t.Cleanup(func() { hostAuthSave = old })
	var saved []byte
	hostAuthSave = func(_ string, raw []byte) error { saved = raw; return nil }
	cred, _, err := decodeCredential(auth.StorageJSON)
	if err != nil {
		t.Fatal(err)
	}
	cred.AccessToken = "rotated"
	if err := persistCredential(refreshTarget{authID: "reauth.json", storageJSON: auth.StorageJSON}, cred); err != nil {
		t.Fatal(err)
	}
	fields, err := decodeFields(saved)
	if err != nil || fields["note"] != "" || fields["disabled"] != true || fields["accessToken"] != "rotated" {
		t.Fatal("executor saved an obsolete relogin hint or changed disabled state")
	}
}
