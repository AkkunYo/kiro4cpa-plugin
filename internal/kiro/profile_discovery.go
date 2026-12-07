package kiro

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
)

// resolveEnterpriseProfile runs before any login credential is handed to CPA.
// Builder ID has no enterprise profile; existing explicit selections are preserved.
func resolveEnterpriseProfile(c Credential, cfg config.PluginConfig) (Credential, error) {
	if c.ProfileArn != "" || (providerFor(c) != ProviderEnterprise && c.AuthMethod != AuthMethodExternalIDP) {
		return c, nil
	}
	if c.AccessToken == "" {
		return c, errors.New("Kiro profile discovery requires a valid access token; sign in again")
	}
	profiles := map[string]bool{}
	for _, region := range restRegionCandidates(c) {
		next := ""
		seen := map[string]bool{}
		for page := 0; ; page++ {
			if page == 10 {
				return c, errors.New("Kiro profile discovery exceeded 10 pages")
			}
			payload := map[string]string{}
			if next != "" {
				payload["nextToken"] = next
			}
			body, _ := json.Marshal(payload)
			headers := managementHeaders(c, cfg, cfg.ClientVersion)
			headers["Content-Type"] = []string{"application/json"}
			resp, err := hostHTTPDo(hostapi.HTTPRequest{
				Method:  http.MethodPost,
				URL:     "https://management." + region + ".kiro.dev/listAvailableProfiles",
				Headers: headers, Body: body,
			})
			if err != nil {
				return c, fmt.Errorf("Kiro profile discovery: %w", err)
			}
			if resp.StatusCode != http.StatusOK {
				return c, fmt.Errorf("Kiro profile discovery failed: HTTP %d", resp.StatusCode)
			}
			var result struct {
				Profiles []struct {
					ARN string `json:"arn"`
				} `json:"profiles"`
				NextToken string `json:"nextToken"`
			}
			if err := json.Unmarshal(resp.Body, &result); err != nil {
				return c, errors.New("Kiro returned an invalid profile list")
			}
			for _, profile := range result.Profiles {
				parts := strings.SplitN(profile.ARN, ":", 6)
				if len(parts) != 6 || parts[0] != "arn" || parts[1] != "aws" || parts[2] != "codewhisperer" || parts[3] != region || parts[4] == "" || !strings.HasPrefix(parts[5], "profile/") || parts[5] == "profile/" {
					return c, errors.New("Kiro returned an invalid profile ARN")
				}
				profiles[profile.ARN] = true
			}
			next = result.NextToken
			if next == "" {
				break
			}
			if seen[next] {
				return c, errors.New("Kiro profile discovery returned a repeated page token")
			}
			seen[next] = true
		}
	}
	if len(profiles) == 0 {
		return c, errors.New("No Kiro enterprise profile found; check your Kiro subscription and IAM Identity Center assignment")
	}
	if len(profiles) != 1 {
		return c, errors.New("Multiple Kiro enterprise profiles found; import a credential with an explicit profileArn")
	}
	for arn := range profiles {
		c.ProfileArn = arn
	}
	return c, nil
}
