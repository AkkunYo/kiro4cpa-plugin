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
		}
	}
	infos = withoutModelExclusions(infos, req.AuthModelRequest)
	return wire.OK(pluginapi.ModelResponse{Provider: models.ProviderName, Models: infos}), nil
}

func fetchModelCatalog(c Credential, cfg config.PluginConfig, callbackID string) ([]models.UpstreamModel, error) {
	headers := managementHeaders(c, cfg, cfg.ClientVersion)
	regions := restRegionCandidates(c)

	type attempt struct {
		region     string
		profileArn string
	}
	var attempts []attempt
	for _, reg := range regions {
		if arn := effectiveProfileARN(c); arn != "" {
			attempts = append(attempts, attempt{region: reg, profileArn: arn})
		}
		attempts = append(attempts, attempt{region: reg, profileArn: ""})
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
			} `json:"models"`
			NextToken string `json:"nextToken"`
		}
		if err := json.Unmarshal(resp.Body, &body); err != nil {
			return nil, fmt.Errorf("decode kiro models: %w", err)
		}
		for _, entry := range body.Models {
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
	APIDomain string                 `json:"apiDomain"`
	FetchedAt string                 `json:"fetchedAt"`
	Models    []models.UpstreamModel `json:"models"`
}

func withCatalog(fields map[string]any, catalog []models.UpstreamModel, now time.Time, cfg config.PluginConfig) map[string]any {
	out := cloneMap(fields)
	// Use the request's config snapshot, not the current domain: a refresh may
	// finish after a domain switch. Readers ignore catalogues from another domain.
	out[catalogKey] = storedCatalog{APIDomain: cfg.EffectiveAPIDomain(), FetchedAt: now.UTC().Format(time.RFC3339), Models: catalog}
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
	if json.Unmarshal(b, &stored) != nil || len(stored.Models) == 0 {
		return nil, false
	}
	// Catalogues written before domain support came from the AWS endpoint.
	if firstNonEmpty(stored.APIDomain, "amazonaws") != config.Get().EffectiveAPIDomain() {
		return nil, false
	}
	return stored.Models, true
}
