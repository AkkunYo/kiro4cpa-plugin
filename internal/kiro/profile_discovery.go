package kiro

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
)

var enterpriseARN = regexp.MustCompile(`^arn:aws:codewhisperer:(us-east-1|eu-central-1):[0-9]{12}:profile/[A-Za-z0-9_.-]+$`)

func validEnterpriseARN(arn string) bool {
	return arn != builderIDPlaceholderARN && arn != socialPlaceholderARN && enterpriseARN.MatchString(arn)
}

func enterpriseAccount(c Credential) bool {
	return c.AuthMethod == AuthMethodExternalIDP || (c.AuthMethod == AuthMethodIDC && strings.EqualFold(providerFor(c), ProviderEnterprise))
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
		endpoint := profileEndpoint{region: region}
		next := ""
		seen := map[string]bool{}
		for page := 0; ; page++ {
			if page >= 10 {
				return c, errors.New("Kiro profile discovery exceeded 10 pages")
			}
			result, err := endpoint.fetchPage(c, cfg, callbackID, next)
			if err != nil {
				return c, err
			}
			for _, profile := range result.Profiles {
				arn := profile.ARN
				if !validEnterpriseARN(arn) || regionFromARN(arn) != region {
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

// Some management hosts expose ListAvailableProfiles only via AWS JSON.
// Keep the selected protocol for the remaining pages of this region.
type profileEndpoint struct {
	region  string
	awsJSON bool
}

func (ep *profileEndpoint) fetchPage(c Credential, cfg config.PluginConfig, callbackID, next string) (profilePage, error) {
	var page profilePage
	payload := struct {
		NextToken  string `json:"nextToken,omitempty"`
		MaxResults int    `json:"maxResults,omitempty"`
	}{NextToken: next}
	headers := managementHeaders(c, cfg, cfg.ClientVersion)
	headers["Content-Type"] = []string{"application/json"}
	path := "/listAvailableProfiles"
	if ep.awsJSON {
		path = "/"
		payload.MaxResults = 10
		headers["Content-Type"] = []string{"application/x-amz-json-1.0"}
		headers["x-amz-target"] = []string{"AmazonCodeWhispererService.ListAvailableProfiles"}
	}
	body, _ := json.Marshal(payload)
	req := hostapi.HTTPRequest{
		HostCallbackID: callbackID, Method: http.MethodPost,
		URL:     "https://" + apiHost(cfg, ep.region, true) + path,
		Headers: headers, Body: body,
	}
	// Retry this read-only page once on transport or server errors, never the grant.
	resp, err := hostHTTPDo(req)
	if err != nil || resp.StatusCode >= 500 {
		resp, err = hostHTTPDo(req)
	}
	if err != nil {
		return page, fmt.Errorf("Kiro profile discovery unavailable. Retry or provide a profile ARN: %s", ep.region)
	}
	if !ep.awsJSON && next == "" && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed) {
		ep.awsJSON = true
		return ep.fetchPage(c, cfg, callbackID, next)
	}
	if resp.StatusCode != http.StatusOK {
		return page, fmt.Errorf("Kiro profile discovery failed. Retry or provide a profile ARN: %s HTTP %d", ep.region, resp.StatusCode)
	}
	if json.Unmarshal(resp.Body, &page) != nil || page.Profiles == nil {
		return page, errors.New("Kiro returned an invalid profile list")
	}
	return page, nil
}

var (
	errProfileRejected   = errors.New("Kiro rejected the profile ARN. Check the ARN and the account assignment")
	errProfileUnverified = errors.New("Could not verify the Kiro profile. Check the account quota in the management panel")
)

// A successful refresh only proves the grant. Check this specific profile in
// its own region, without the quota fetcher's fallback to an unscoped request.
// Reuse the returned identity so host polling need not make another request.
func verifyEnterpriseImport(c Credential, cfg config.PluginConfig) (Credential, error) {
	if !validEnterpriseARN(c.ProfileArn) {
		return c, errProfileRejected
	}
	version := usageAPIClientVersion
	resp, err := sendUsageRequest(c, cfg, &version, hostapi.HTTPRequest{
		Method: http.MethodGet,
		URL:    identityURL(c, cfg, regionFromARN(c.ProfileArn)),
	})
	if err != nil {
		return c, errProfileUnverified
	}
	if resp.StatusCode == http.StatusBadRequest && strings.Contains(string(resp.Body), "Invalid profileArn") {
		return c, errProfileRejected
	}
	var data struct {
		usageUserInfo
		usageLimits
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(resp.Body, &data) != nil {
		return c, errProfileUnverified
	}
	if user := data.UserInfo; user != nil {
		c.Email = firstNonEmpty(c.Email, user.Email)
		c.UserID = firstNonEmpty(c.UserID, user.UserID)
	}
	if c.Email == "" && c.UserID == "" && len(data.UsageBreakdownList) == 0 {
		return c, errProfileUnverified
	}
	return c, nil
}
