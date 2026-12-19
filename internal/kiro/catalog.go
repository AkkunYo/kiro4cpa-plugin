package kiro

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/models"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/wire"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// The per-account model catalogue: fetched from ListAvailableModels on refresh
// and stored in the auth file, so CPA registration never waits on the network.
const (
	catalogKey    = "kiro4cpa_models"
	maxModelPages = 10
)

type authModelRPC struct {
	pluginapi.AuthModelRequest
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

// handleModelForAuth reads only the stored catalogue so CPA registration never waits on the network.
func handleModelForAuth(request []byte) ([]byte, error) {
	var req authModelRPC
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	infos := models.GetDefaultModelInfos()
	if fields, err := decodeFields(req.StorageJSON); err == nil {
		if catalog, ok := catalogFrom(fields); ok {
			infos = models.ToModelInfos(catalog)
		} else if catalogProfile(fields) != "" {
			// The generic free-tier list is not an enterprise entitlement.
			infos = nil
		}
	}
	infos = withoutModelExclusions(infos, req.AuthModelRequest)
	return wire.OK(pluginapi.ModelResponse{Provider: models.ProviderName, Models: infos}), nil
}

func fetchModelCatalog(c Credential, cfg config.PluginConfig, callbackID string) ([]models.UpstreamModel, error) {
	headers := managementHeaders(c, cfg, cfg.ClientVersion)
	attempts, err := managementTargets(c)
	if err != nil {
		return nil, err
	}

	var lastErr error
	for idx, att := range attempts {
		all, err := fetchModelCatalogPages(c, cfg, att.region, att.profileArn, headers, callbackID)
		if err == nil {
			return all, nil
		}
		lastErr = err

		var up *UpstreamError
		if errors.As(err, &up) {
			if up.Kind == ErrTokenInvalid || unsupportedManagementVersion(up.Status, []byte(up.Body)) {
				return nil, err
			}
			if profileRejected(c, up) {
				return nil, errProfileRejected
			}
			shouldRetry := up.Status == http.StatusForbidden ||
				(up.Status == http.StatusBadRequest &&
					(strings.Contains(up.Body, "Invalid profileArn") || strings.Contains(up.Body, "Improperly formed request")))
			if shouldRetry && idx+1 < len(attempts) {
				continue
			}
		}
		break
	}
	return nil, lastErr
}

func fetchModelCatalogPages(c Credential, cfg config.PluginConfig, region, profileArn string, headers map[string][]string, callbackID string) ([]models.UpstreamModel, error) {
	var all []models.UpstreamModel
	nextToken := ""
	for page := 0; page < maxModelPages; page++ {
		resp, err := hostHTTPDo(hostapi.HTTPRequest{
			HostCallbackID: callbackID,
			Method:         http.MethodGet,
			URL:            listModelsURLWith(c, cfg, region, profileArn, nextToken),
			Headers:        headers,
		})
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			if unsupportedManagementVersion(resp.StatusCode, resp.Body) {
				return nil, managementVersionError(cfg.ClientVersion)
			}
			return nil, classifyUpstream(resp.StatusCode, resp.Body)
		}
		var body struct {
			Models []struct {
				models.UpstreamModel
				Schema any `json:"additionalModelRequestFieldsSchema"`
				// Ignore malformed optional rates without losing a model page.
				Multiplier any `json:"rateMultiplier"`
				Unit       any `json:"rateUnit"`
			} `json:"models"`
			NextToken string `json:"nextToken"`
		}
		if err := json.Unmarshal(resp.Body, &body); err != nil {
			return nil, fmt.Errorf("decode kiro models: %w", err)
		}
		for _, entry := range body.Models {
			if multiplier, ok := entry.Multiplier.(float64); ok && multiplier >= 0 {
				entry.RateMultiplier = &multiplier
			}
			if unit, ok := entry.Unit.(string); ok {
				entry.RateUnit = models.RateUnit(unit)
			}
			// Store only the enum, not the full schema in every credential.
			entry.SupportedEfforts = schemaEfforts(entry.Schema)
			all = append(all, entry.UpstreamModel)
		}
		if body.NextToken == "" {
			if len(all) == 0 {
				return nil, errors.New("kiro returned an empty model list")
			}
			return all, nil
		}
		nextToken = body.NextToken
	}
	return nil, fmt.Errorf("kiro model list exceeded %d pages", maxModelPages)
}

func catalogEfforts(fields map[string]any, modelID string) []string {
	if !strings.HasPrefix(modelID, "claude-") {
		return nil
	}
	catalog, _ := catalogFrom(fields)
	for _, model := range catalog {
		if strings.EqualFold(strings.TrimSpace(model.ModelID), modelID) {
			return model.SupportedEfforts
		}
	}
	return nil
}

type storedCatalog struct {
	APIDomain  string                 `json:"apiDomain"`
	ProfileArn string                 `json:"profileArn,omitempty"`
	Rejected   bool                   `json:"rejected,omitempty"`
	FetchedAt  string                 `json:"fetchedAt"`
	Models     []models.UpstreamModel `json:"models"`
}

// Model registration also accepts partial host records. Inspect only the
// routing fields; do not require a usable access token to read the cache.
func catalogProfile(fields map[string]any) string {
	arn, _ := fields["profileArn"].(string)
	if arn == "" {
		return ""
	}
	var c Credential
	c.AuthMethod, _ = fields["authMethod"].(string)
	c.Provider, _ = fields["kiroProvider"].(string)
	c.LegacyProvider, _ = fields["provider"].(string)
	c.StartURL, _ = fields["startUrl"].(string)
	if enterpriseAccount(c.normalized()) {
		return arn
	}
	return ""
}

func withCatalog(fields map[string]any, catalog []models.UpstreamModel, now time.Time, cfg config.PluginConfig) map[string]any {
	out := cloneMap(fields)
	// Use the request's config snapshot, not the current domain: a refresh may
	// finish after a domain switch. Readers ignore catalogues from another domain.
	profile := catalogProfile(fields)
	out[catalogKey] = storedCatalog{
		APIDomain: cfg.EffectiveAPIDomain(), FetchedAt: now.UTC().Format(time.RFC3339),
		ProfileArn: profile, Rejected: profile != "" && catalog == nil, Models: catalog,
	}
	return out
}

func catalogFrom(fields map[string]any) ([]models.UpstreamModel, bool) {
	raw, ok := fields[catalogKey]
	if !ok {
		return nil, false
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, false
	}
	var stored storedCatalog
	if json.Unmarshal(b, &stored) != nil || stored.ProfileArn != catalogProfile(fields) {
		return nil, false
	}
	// Catalogues written before domain support came from the AWS endpoint.
	if firstNonEmpty(stored.APIDomain, "amazonaws") != config.Get().EffectiveAPIDomain() {
		return nil, false
	}
	if stored.Rejected && stored.ProfileArn != "" {
		// Wait for the next scheduled refresh. Treating this as a missing
		// catalogue would immediately refresh the same rejected profile again.
		return nil, true
	}
	return stored.Models, len(stored.Models) > 0
}
