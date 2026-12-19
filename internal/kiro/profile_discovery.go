package kiro

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
)

var enterpriseARN = regexp.MustCompile(`^arn:aws:codewhisperer:(us-east-1|eu-central-1):[0-9]{12}:profile/[A-Za-z0-9_.-]+$`)

func enterpriseAccount(c Credential) bool {
	return c.AuthMethod == AuthMethodExternalIDP || (c.AuthMethod == AuthMethodIDC && providerFor(c) == ProviderEnterprise)
}

// Resolve only a unique enterprise profile across all pages in both regions.
// A partial result cannot establish uniqueness. Never change the OIDC region.
func resolveEnterpriseProfile(c Credential, cfg config.PluginConfig, callbackID string) (Credential, error) {
	if c.ProfileArn != "" || !enterpriseAccount(c) {
		return c, nil
	}
	if c.AccessToken == "" {
		return c, errors.New("Kiro profile discovery requires a valid access token. Sign in again")
	}
	var selected string
	for _, region := range restRegionCandidates(c) {
		next := ""
		seen := map[string]bool{}
		for page := 0; ; page++ {
			if page >= 10 {
				return c, errors.New("Kiro profile discovery exceeded 10 pages")
			}
			result, err := fetchProfilePage(c, cfg, callbackID, region, next)
			if err != nil {
				return c, err
			}
			for _, profile := range result.Profiles {
				arn := profile.ARN
				if !enterpriseARN.MatchString(arn) || regionFromARN(arn) != region {
					return c, errors.New("Kiro returned an invalid profile ARN")
				}
				if selected != "" && selected != arn {
					return c, errors.New("Multiple Kiro profiles found. Import the enterprise credential with a profile ARN")
				}
				selected = arn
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
	if selected == "" {
		return c, errors.New("No Kiro profile found. Check the subscription and IAM Identity Center assignment")
	}
	c.ProfileArn = selected
	return c, nil
}

type profilePage struct {
	Profiles []struct {
		ARN string `json:"arn"`
	} `json:"profiles"`
	NextToken string `json:"nextToken"`
}

func fetchProfilePage(c Credential, cfg config.PluginConfig, callbackID, region, next string) (profilePage, error) {
	var page profilePage
	body, _ := json.Marshal(struct {
		NextToken string `json:"nextToken,omitempty"`
	}{next})
	headers := managementHeaders(c, cfg, cfg.ClientVersion)
	headers["Content-Type"] = []string{"application/json"}
	req := hostapi.HTTPRequest{
		HostCallbackID: callbackID, Method: http.MethodPost,
		URL:     "https://" + apiHost(cfg, region, true) + "/listAvailableProfiles",
		Headers: headers, Body: body,
	}
	// Retry this read-only page once on transport or server errors, never the grant.
	resp, err := hostHTTPDo(req)
	if err != nil || resp.StatusCode >= 500 {
		resp, err = hostHTTPDo(req)
	}
	if err != nil {
		return page, fmt.Errorf("Kiro profile discovery unavailable. Retry or provide a profile ARN: %s", region)
	}
	if resp.StatusCode != http.StatusOK {
		return page, fmt.Errorf("Kiro profile discovery failed. Retry or provide a profile ARN: %s HTTP %d", region, resp.StatusCode)
	}
	if json.Unmarshal(resp.Body, &page) != nil || page.Profiles == nil {
		return page, errors.New("Kiro returned an invalid profile list")
	}
	return page, nil
}
