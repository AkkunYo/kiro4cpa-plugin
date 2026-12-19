package kiro

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/AkkunYo/kiro4cpa-plugin/internal/config"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/hostapi"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/models"
	"github.com/AkkunYo/kiro4cpa-plugin/internal/wire"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type quotaFetchRPC struct {
	pluginapi.QuotaFetchRequest
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

type usageLimits struct {
	SubscriptionInfo *struct {
		SubscriptionTitle string `json:"subscriptionTitle"`
	} `json:"subscriptionInfo"`
	UsageBreakdownList []usageItem `json:"usageBreakdownList"`
}

type usageItem struct {
	ResourceType  string        `json:"resourceType"`
	DisplayName   string        `json:"displayName"`
	Used          float64       `json:"currentUsageWithPrecision"`
	Limit         float64       `json:"usageLimitWithPrecision"`
	NextDateReset float64       `json:"nextDateReset"`
	FreeTrialInfo *usageAllowed `json:"freeTrialInfo"`
	Bonuses       []usageBonus  `json:"bonuses"`
}

type usageAllowed struct {
	Used   float64 `json:"currentUsageWithPrecision"`
	Limit  float64 `json:"usageLimitWithPrecision"`
	Expiry float64 `json:"freeTrialExpiry"`
	Status string  `json:"freeTrialStatus"`
}

type usageBonus struct {
	DisplayName string  `json:"displayName"`
	Used        float64 `json:"currentUsage"`
	Limit       float64 `json:"usageLimit"`
	ExpiresAt   float64 `json:"expiresAt"`
	Status      string  `json:"status"`
}

// Kiro keeps a used-up or expired free trial and bonus in the response with
// status EXPIRED. Like kiro.rs, only ACTIVE ones count; a missing status does not.
const quotaActive = "ACTIVE"

func handleQuotaDescribe() ([]byte, error) {
	return wire.OK(pluginapi.QuotaDescribeResponse{SupportedProviders: []string{models.ProviderName}, DisplayName: "Kiro"}), nil
}

func (r quotaFetchRPC) refreshTarget() refreshTarget {
	return refreshTarget{authID: r.AuthID, path: r.Attributes["path"], callbackID: r.HostCallbackID, storageJSON: r.StorageJSON}
}

// handleQuotaFetch refreshes a rejected token like the executor does, so the
// panel shows quota between scheduled refreshes too.
func handleQuotaFetch(request []byte) ([]byte, error) {
	var req quotaFetchRPC
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}
	cred, _, err := decodeCredential(req.StorageJSON)
	if err != nil {
		return wire.ErrorStatus("invalid_credential", err.Error(), http.StatusUnauthorized, false), nil
	}
	cfg := config.Get()
	labels := quotaLabelsFor(cfg.QuotaLanguage)
	body, err := withRefresh(req.refreshTarget(), cred, func(c Credential) ([]byte, error) {
		return fetchUsageLimits(c, cfg, req.HostCallbackID)
	})
	if err != nil {
		if errors.Is(err, errProfileRejected) {
			return wire.ErrorStatus("invalid_profile", labels.invalidProfile, http.StatusBadRequest, false), nil
		}
		var up *UpstreamError
		if errors.As(err, &up) && up.Kind == ErrTokenInvalid {
			return wire.ErrorStatus("quota_auth_failed", labels.authFailed, http.StatusUnauthorized, false), nil
		}
		return upstreamErrorEnvelope(err), nil
	}
	var limits usageLimits
	if err := json.Unmarshal(body, &limits); err != nil {
		return wire.ErrorStatus("upstream_error", "decode kiro usage limits: "+err.Error(), http.StatusBadGateway, true), nil
	}
	if len(limits.UsageBreakdownList) == 0 {
		return wire.ErrorStatus("quota_unavailable", labels.unavailable, http.StatusBadGateway, true), nil
	}
	return wire.OK(quotaResponse(limits, labels)), nil
}

// fetchUsageLimits follows the same profile and region policy as model discovery.
func fetchUsageLimits(cred Credential, cfg config.PluginConfig, callbackID string) ([]byte, error) {
	version := usageAPIClientVersion
	attempts, err := managementTargets(cred)
	if err != nil {
		return nil, err
	}

	var lastResp *hostapi.HTTPResponse
	var lastErr error
	for idx, att := range attempts {
		resp, err := sendUsageRequest(cred, cfg, &version, hostapi.HTTPRequest{
			HostCallbackID: callbackID,
			Method:         http.MethodGet,
			URL:            usageLimitsURLWith(cred, cfg, att.region, att.profileArn),
		})
		if err == nil && unsupportedManagementVersion(resp.StatusCode, resp.Body) {
			return nil, managementVersionError(version)
		}
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusOK {
			return resp.Body, nil
		}

		lastResp = resp
		// Authentication is independent of region/profile fallback. Preserve it
		// so withRefresh can renew the token before trying other endpoints.
		up := classifyUpstream(resp.StatusCode, resp.Body)
		if up.Kind == ErrTokenInvalid {
			return nil, up
		}
		if profileRejected(cred, up) {
			return nil, errProfileRejected
		}
		bodyStr := string(resp.Body)
		shouldRetry := resp.StatusCode == http.StatusForbidden ||
			(resp.StatusCode == http.StatusBadRequest &&
				(strings.Contains(bodyStr, "Invalid profileArn") || strings.Contains(bodyStr, "Improperly formed request")))

		if shouldRetry && idx+1 < len(attempts) {
			continue
		}
		break
	}

	if lastResp != nil {
		return nil, classifyUpstream(lastResp.StatusCode, lastResp.Body)
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("no available quota endpoint")
}

// A version rejection is independent of profile and region. Retry this URL
// once and use the effective version for any later regional fallback.
func sendUsageRequest(c Credential, cfg config.PluginConfig, version *string, req hostapi.HTTPRequest) (*hostapi.HTTPResponse, error) {
	for {
		req.Headers = managementHeaders(c, cfg, *version)
		resp, err := hostHTTPDo(req)
		if err != nil || *version == cfg.ClientVersion || !unsupportedManagementVersion(resp.StatusCode, resp.Body) {
			return resp, err
		}
		*version = cfg.ClientVersion
	}
}

func usageLimitsURL(c Credential, cfg config.PluginConfig) string {
	return usageLimitsURLWith(c, cfg, c.restRegion(), effectiveProfileARN(c))
}

func usageLimitsURLWith(c Credential, cfg config.PluginConfig, region, profileArn string) string {
	q := url.Values{"origin": {"AI_EDITOR"}, "resourceType": {"AGENTIC_REQUEST"}}
	if profileArn != "" {
		q.Set("profileArn", profileArn)
	}
	if region == "" {
		region = c.restRegion()
	}
	return "https://" + apiHost(cfg, region, true) + "/getUsageLimits?" + q.Encode()
}

// CPA supplies no locale in QuotaFetchRequest. Keep labels consistent across
// one response, even if the plugin configuration changes during the fetch.
type quotaLabels struct {
	monthly, trial, bonus, namedBonus, used, limit, exhausted string
	authFailed, unavailable, invalidProfile                   string
}

func quotaLabelsFor(language string) quotaLabels {
	switch language {
	case "en":
		return quotaLabels{
			monthly: "Monthly", trial: "Free trial", bonus: "Bonus", namedBonus: "Bonus (%s)",
			used: "Used", limit: "Limit", exhausted: " · Quota exhausted",
			authFailed:     "Quota authentication failed. Authorize the Kiro account again",
			unavailable:    "Kiro returned no usage data. Try again later",
			invalidProfile: "Please check the Kiro profile ARN and the account assignment",
		}
	case "zh-TW":
		return quotaLabels{
			monthly: "月度", trial: "免費試用", bonus: "贈送", namedBonus: "贈送（%s）",
			used: "已用", limit: "上限", exhausted: " · 額度已用完",
			authFailed:     "額度查詢驗證失敗，請重新授權 Kiro 帳號",
			unavailable:    "Kiro 未傳回用量資料，請稍後重試",
			invalidProfile: "請檢查 Kiro Profile ARN 和帳號的指派權限",
		}
	default:
		return quotaLabels{
			monthly: "月度", trial: "免费试用", bonus: "赠送", namedBonus: "赠送（%s）",
			used: "已用", limit: "上限", exhausted: "；额度已用完",
			authFailed:     "额度查询认证失败，请重新授权 Kiro 账号",
			unavailable:    "Kiro 未返回用量数据，请稍后重试",
			invalidProfile: "请检查 Kiro Profile ARN 和账号的分配权限",
		}
	}
}

func quotaResponse(l usageLimits, labels quotaLabels) pluginapi.QuotaFetchResponse {
	var out pluginapi.QuotaFetchResponse
	if l.SubscriptionInfo != nil && l.SubscriptionInfo.SubscriptionTitle != "" {
		out.Subscription = &pluginapi.QuotaSubscription{Plan: l.SubscriptionInfo.SubscriptionTitle}
	}
	for _, it := range l.UsageBreakdownList {
		name := firstNonEmpty(it.DisplayName, it.ResourceType, "Credit")
		key := strings.ToLower(firstNonEmpty(it.ResourceType, "credit"))
		used, limit := it.Used, it.Limit
		buckets := []pluginapi.QuotaBucket{labels.bucket("monthly", labels.monthly, it.Used, it.Limit, it.NextDateReset)}
		if t := it.FreeTrialInfo; t != nil && t.Status == quotaActive && t.Limit > 0 {
			used, limit = used+t.Used, limit+t.Limit
			buckets = append(buckets, labels.bucket("free_trial", labels.trial, t.Used, t.Limit, t.Expiry))
		}
		for _, b := range it.Bonuses {
			if b.Status == quotaActive && b.Limit > 0 {
				used, limit = used+b.Used, limit+b.Limit
				label := labels.bonus
				if b.DisplayName != "" {
					label = fmt.Sprintf(labels.namedBonus, b.DisplayName)
				}
				buckets = append(buckets, labels.bucket(firstNonEmpty(b.DisplayName, "bonus"), label, b.Used, b.Limit, b.ExpiresAt))
			}
		}
		// The summary is the total usable credit, as kiro.rs reports it.
		out.Summary = append(out.Summary,
			pluginapi.QuotaMetric{Key: key + "_used", Label: labels.used, Value: used, Unit: name},
			pluginapi.QuotaMetric{Key: key + "_limit", Label: labels.limit, Value: limit, Unit: name},
		)
		out.Groups = append(out.Groups, pluginapi.QuotaGroup{DisplayName: name, Buckets: buckets})
	}
	return out
}

func (labels quotaLabels) bucket(window, label string, used, limit, resetUnix float64) pluginapi.QuotaBucket {
	// The official panel uses Description as the row label. CPA's SDK drops
	// unknown displayName fields, so keep the category and amounts concise here.
	b := pluginapi.QuotaBucket{Window: window, Description: fmt.Sprintf("%s · %s / %s", label, trimFloat(used), trimFloat(limit))}
	if limit > 0 {
		b.RemainingFraction = max(0, min(1, 1-used/limit))
		if used >= limit {
			b.Description += labels.exhausted
		}
	}
	if resetUnix > 0 {
		b.ResetTime = time.Unix(int64(resetUnix), 0).UTC().Format(time.RFC3339)
	}
	return b
}

func trimFloat(v float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
}
