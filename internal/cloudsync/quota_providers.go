package cloudsync

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func parseFlexibleFloat(v any) (float64, bool) {
	switch val := v.(type) {
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return 0, false
		}
		return val, true
	case int64:
		return float64(val), true
	case int:
		return float64(val), true
	case json.Number:
		f, err := val.Float64()
		return f, err == nil
	case string:
		clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(val), "$"))
		if clean == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(clean, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func roundMoney(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func doBearerGetJSON(ctx context.Context, client *http.Client, fullURL, bearer string, extraHeaders map[string]string, out any) (int, http.Header, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return 0, nil, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "internet-resource-manager/1.0")
	for k, v := range extraHeaders {
		if strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrUpstreamUnavail, err)
	}
	defer resp.Body.Close()

	body, err := readBoundedBody(resp.Body, 4<<20)
	if err != nil {
		return resp.StatusCode, resp.Header, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return resp.StatusCode, resp.Header, ErrInvalidCredentials
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, resp.Header, fmt.Errorf("上游 API 返回状态 %d", resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return resp.StatusCode, resp.Header, fmt.Errorf("解析 JSON 响应失败: %w", err)
		}
	}
	return resp.StatusCode, resp.Header, nil
}

// ============================================================================
// 1. TikHub (GET /api/v1/tikhub/user/get_user_info)
// ============================================================================

type TikHubAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *TikHubAdapter) ProviderKey() string { return "tikhub" }

func (a *TikHubAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.tikhub.io"
}

func (a *TikHubAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	key := creds.Get("apiKey")
	if len(key) < 8 || strings.ContainsAny(key, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiKey": key}, MaskSecret(key), nil
}

func (a *TikHubAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	key := clean.Get("apiKey")

	var resp struct {
		Code       int    `json:"code"`
		Message    string `json:"message"`
		APIKeyData struct {
			APIKeyName   string   `json:"api_key_name"`
			APIKeyScopes []string `json:"api_key_scopes"`
			ExpiresAt    string   `json:"expires_at"`
		} `json:"api_key_data"`
		UserData struct {
			Email           string  `json:"email"`
			Balance         float64 `json:"balance"`
			FreeCredit      float64 `json:"free_credit"`
			AccountDisabled bool    `json:"account_disabled"`
		} `json:"user_data"`
	}
	if _, _, err := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/api/v1/tikhub/user/get_user_info", key, nil, &resp); err != nil {
		return UnifiedSnapshot{}, err
	}
	if resp.Code != 0 && resp.Code != 200 {
		if resp.Code == 401 || resp.Code == 403 {
			return UnifiedSnapshot{}, ErrInvalidCredentials
		}
		return UnifiedSnapshot{}, fmt.Errorf("TikHub 返回异常状态 (%d): %s", resp.Code, resp.Message)
	}

	var usedToday float64
	var dailyResp struct {
		Data any `json:"data"`
	}
	if _, _, derr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/api/v1/tikhub/user/get_user_daily_usage", key, nil, &dailyResp); derr == nil {
		switch d := dailyResp.Data.(type) {
		case map[string]any:
			if v, ok := parseFlexibleFloat(d["today_cost"]); ok {
				usedToday = v
			} else if v, ok := parseFlexibleFloat(d["total_cost"]); ok {
				usedToday = v
			}
		}
	}

	ident := firstNonEmpty(resp.UserData.Email, resp.APIKeyData.APIKeyName)
	scopes := resp.APIKeyData.APIKeyScopes
	if len(scopes) == 0 {
		scopes = []string{"user:info:read"}
	}
	var acctNames []string
	if ident != "" {
		acctNames = []string{ident}
	}

	return UnifiedSnapshot{
		Provider:     "tikhub",
		AccountNames: acctNames,
		Scopes:       scopes,
		Quota: &QuotaSnapshot{
			Balance:         roundMoney(resp.UserData.Balance),
			BalanceKnown:    true,
			Unit:            "USD",
			UsedToday:       roundMoney(usedToday),
			FreeCredit:      roundMoney(resp.UserData.FreeCredit),
			AccountDisabled: resp.UserData.AccountDisabled,
			KeyExpiresAt:    parseFlexibleDate(resp.APIKeyData.ExpiresAt),
		},
		AccountHint: &SyncedAccountHint{
			PresetKey:   "tikhub",
			Platform:    "TikHub",
			Identifier:  ident,
			Category:    "api_platform",
			Ecosystem:   "overseas",
			Region:      "GLOBAL",
			SecurityURL: "https://user.tikhub.io/",
		},
	}, nil
}

// ============================================================================
// 2. OpenRouter (/api/v1/credits + /api/v1/key)
// ============================================================================

type OpenRouterAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *OpenRouterAdapter) ProviderKey() string { return "openrouter" }

func (a *OpenRouterAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://openrouter.ai/api/v1"
}

func (a *OpenRouterAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	key := creds.Get("apiKey")
	if len(key) < 10 || strings.ContainsAny(key, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiKey": key}, MaskSecret(key), nil
}

func (a *OpenRouterAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	key := clean.Get("apiKey")

	quota := &QuotaSnapshot{Unit: "USD"}
	var scopes []string
	var label string
	anyOK := false

	var creditsResp struct {
		Data struct {
			TotalCredits float64 `json:"total_credits"`
			TotalUsage   float64 `json:"total_usage"`
		} `json:"data"`
	}
	cCode, _, cErr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/credits", key, nil, &creditsResp)
	if cErr == nil {
		anyOK = true
		scopes = append(scopes, "credits:read")
		quota.Balance = roundMoney(creditsResp.Data.TotalCredits - creditsResp.Data.TotalUsage)
		quota.BalanceKnown = true
		quota.Limit = roundMoney(creditsResp.Data.TotalCredits)
		quota.UsedMonth = roundMoney(creditsResp.Data.TotalUsage)
	} else if cCode == http.StatusUnauthorized {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}

	var keyResp struct {
		Data struct {
			Label          string   `json:"label"`
			Usage          float64  `json:"usage"`
			UsageDaily     float64  `json:"usage_daily"`
			UsageMonthly   float64  `json:"usage_monthly"`
			Limit          *float64 `json:"limit"`
			LimitRemaining *float64 `json:"limit_remaining"`
			ExpiresAt      string   `json:"expires_at"`
		} `json:"data"`
	}
	kCode, _, kErr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/key", key, nil, &keyResp)
	if kErr == nil {
		anyOK = true
		scopes = append(scopes, "key:read")
		label = strings.TrimSpace(keyResp.Data.Label)
		quota.UsedToday = roundMoney(keyResp.Data.UsageDaily)
		if keyResp.Data.UsageMonthly > 0 {
			quota.UsedMonth = roundMoney(keyResp.Data.UsageMonthly)
		} else if quota.UsedMonth == 0 && keyResp.Data.Usage > 0 {
			quota.UsedMonth = roundMoney(keyResp.Data.Usage)
		}
		if !quota.BalanceKnown && keyResp.Data.LimitRemaining != nil {
			quota.Balance = roundMoney(*keyResp.Data.LimitRemaining)
			quota.BalanceKnown = true
		}
		if quota.Limit == 0 && keyResp.Data.Limit != nil {
			quota.Limit = roundMoney(*keyResp.Data.Limit)
		}
		if keyResp.Data.ExpiresAt != "" {
			quota.KeyExpiresAt = parseFlexibleDate(keyResp.Data.ExpiresAt)
		}
	} else if !anyOK && (kCode == http.StatusUnauthorized || kCode == http.StatusForbidden) {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}

	if !anyOK {
		if kErr != nil {
			return UnifiedSnapshot{}, kErr
		}
		return UnifiedSnapshot{}, cErr
	}

	var acctNames []string
	if label != "" {
		acctNames = []string{label}
	}

	return UnifiedSnapshot{
		Provider:     "openrouter",
		AccountNames: acctNames,
		Scopes:       scopes,
		Quota:        quota,
		AccountHint: &SyncedAccountHint{
			PresetKey:   "openrouter",
			Platform:    "OpenRouter",
			Identifier:  label,
			Category:    "api_platform",
			Ecosystem:   "overseas",
			Region:      "US",
			SecurityURL: "https://openrouter.ai/settings/keys",
		},
	}, nil
}

// ============================================================================
// 3. DeepSeek (/user/balance)
// ============================================================================

type DeepSeekAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *DeepSeekAdapter) ProviderKey() string { return "deepseek" }

func (a *DeepSeekAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.deepseek.com"
}

func (a *DeepSeekAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	key := creds.Get("apiKey")
	if len(key) < 10 || strings.ContainsAny(key, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiKey": key}, MaskSecret(key), nil
}

func (a *DeepSeekAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	key := clean.Get("apiKey")

	var resp struct {
		IsAvailable  bool `json:"is_available"`
		BalanceInfos []struct {
			Currency        string `json:"currency"`
			TotalBalance    string `json:"total_balance"`
			GrantedBalance  string `json:"granted_balance"`
			ToppedUpBalance string `json:"topped_up_balance"`
		} `json:"balance_infos"`
	}
	if _, _, err := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/user/balance", key, nil, &resp); err != nil {
		return UnifiedSnapshot{}, err
	}

	unit := "CNY"
	var totalBal, grantedBal float64
	if len(resp.BalanceInfos) > 0 {
		chosen := resp.BalanceInfos[0]
		for _, bi := range resp.BalanceInfos {
			v, _ := parseFlexibleFloat(bi.TotalBalance)
			if v > 0 {
				chosen = bi
				break
			}
			if strings.EqualFold(bi.Currency, "CNY") {
				chosen = bi
			}
		}
		if chosen.Currency != "" {
			unit = strings.ToUpper(strings.TrimSpace(chosen.Currency))
		}
		totalBal, _ = parseFlexibleFloat(chosen.TotalBalance)
		grantedBal, _ = parseFlexibleFloat(chosen.GrantedBalance)
	}

	return UnifiedSnapshot{
		Provider: "deepseek",
		Scopes:   []string{"user:balance:read"},
		Quota: &QuotaSnapshot{
			Balance:      roundMoney(totalBal),
			BalanceKnown: true,
			Unit:         unit,
			FreeCredit:   roundMoney(grantedBal),
		},
		AccountHint: &SyncedAccountHint{
			PresetKey:   "deepseek",
			Platform:    "DeepSeek 开放平台",
			Category:    "api_platform",
			Ecosystem:   "domestic",
			Region:      "CN",
			SecurityURL: "https://platform.deepseek.com/api_keys",
		},
	}, nil
}

// ============================================================================
// 4. 302.AI (/dashboard/balance)
// ============================================================================

type AI302Adapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *AI302Adapter) ProviderKey() string { return "ai_302" }

func (a *AI302Adapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.302.ai"
}

func (a *AI302Adapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	key := creds.Get("apiKey")
	if len(key) < 8 || strings.ContainsAny(key, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiKey": key}, MaskSecret(key), nil
}

func (a *AI302Adapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	key := clean.Get("apiKey")

	var raw map[string]any
	if _, _, err := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/dashboard/balance", key, nil, &raw); err != nil {
		return UnifiedSnapshot{}, err
	}
	if codeVal, ok := parseFlexibleFloat(raw["code"]); ok && codeVal != 0 && codeVal != 200 {
		if codeVal == 401 || codeVal == 403 || codeVal == -1 {
			return UnifiedSnapshot{}, ErrInvalidCredentials
		}
		msg, _ := raw["msg"].(string)
		if msg == "" {
			msg, _ = raw["message"].(string)
		}
		return UnifiedSnapshot{}, fmt.Errorf("302.AI 返回错误 (%.0f): %s", codeVal, msg)
	}

	var bal float64
	var balFound bool
	if dataMap, ok := raw["data"].(map[string]any); ok {
		bal, balFound = parseFlexibleFloat(dataMap["balance"])
	}
	if !balFound {
		bal, balFound = parseFlexibleFloat(raw["balance"])
	}
	if !balFound {
		return UnifiedSnapshot{}, fmt.Errorf("302.AI 响应未包含有效 balance 字段")
	}

	return UnifiedSnapshot{
		Provider: "ai_302",
		Scopes:   []string{"dashboard:balance:read"},
		Quota: &QuotaSnapshot{
			Balance:      roundMoney(bal),
			BalanceKnown: true,
			Unit:         "USD",
		},
		AccountHint: &SyncedAccountHint{
			PresetKey:   "ai_302",
			Platform:    "302.AI",
			Category:    "api_platform",
			Ecosystem:   "overseas",
			Region:      "GLOBAL",
			SecurityURL: "https://302.ai/",
		},
	}, nil
}

// ============================================================================
// 5. New API / One API / VoAPI Relay
// ============================================================================

type NewAPIAdapter struct {
	HTTPClient *http.Client
}

func (a *NewAPIAdapter) ProviderKey() string { return "new_api" }

func normalizeRelayBaseURL(raw string) (string, error) {
	clean := strings.TrimRight(strings.TrimSpace(raw), "/")
	clean = strings.TrimSuffix(clean, "/v1")
	if clean == "" {
		return "", ErrInvalidCredentials
	}
	u, err := url.Parse(clean)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return "", ErrInvalidCredentials
	}
	return clean, nil
}

func (a *NewAPIAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	base, err := normalizeRelayBaseURL(creds.Get("baseUrl"))
	if err != nil {
		return nil, "", ErrInvalidCredentials
	}
	tok := creds.Get("accessToken")
	if len(tok) < 8 || strings.ContainsAny(tok, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	out := Credentials{
		"baseUrl":     base,
		"accessToken": tok,
	}
	if uid := creds.Get("userId"); uid != "" {
		if strings.ContainsAny(uid, " \t\r\n") {
			return nil, "", ErrInvalidCredentials
		}
		out["userId"] = uid
	}
	return out, MaskSecret(tok), nil
}

func (a *NewAPIAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	base := clean.Get("baseUrl")
	tok := clean.Get("accessToken")
	uid := clean.Get("userId")

	extra := map[string]string{}
	if uid != "" {
		extra["New-Api-User"] = uid
		extra["VoApi-User"] = uid
		extra["Rix-Api-User"] = uid
	}

	uParsed, _ := url.Parse(base)
	hostTitle := "New API 中转站"
	if uParsed != nil && uParsed.Hostname() != "" {
		hostTitle = "New API (" + uParsed.Hostname() + ")"
	}

	trySelf := func() (UnifiedSnapshot, bool, error) {
		var selfResp struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
			Data    struct {
				ID          int64  `json:"id"`
				Username    string `json:"username"`
				DisplayName string `json:"display_name"`
				Email       string `json:"email"`
				Status      int    `json:"status"`
				Quota       int64  `json:"quota"`
				UsedQuota   int64  `json:"used_quota"`
			} `json:"data"`
		}
		code, _, sErr := doBearerGetJSON(ctx, a.HTTPClient, base+"/api/user/self", tok, extra, &selfResp)
		if sErr != nil {
			return UnifiedSnapshot{}, false, sErr
		}
		if !selfResp.Success {
			if code == http.StatusUnauthorized || code == http.StatusForbidden || strings.Contains(strings.ToLower(selfResp.Message), "token") || strings.Contains(strings.ToLower(selfResp.Message), "权") {
				return UnifiedSnapshot{}, false, ErrInvalidCredentials
			}
			return UnifiedSnapshot{}, false, fmt.Errorf("New API /api/user/self 返回失败: %s", selfResp.Message)
		}
		// Standard One API / New API ratio: 500,000 quota units = $1.00 USD
		const quotaPerUSD = 500000.0
		bal := roundMoney(float64(selfResp.Data.Quota) / quotaPerUSD)
		used := roundMoney(float64(selfResp.Data.UsedQuota) / quotaPerUSD)
		ident := firstNonEmpty(selfResp.Data.Email, selfResp.Data.Username, selfResp.Data.DisplayName)
		var acctNames []string
		if n := firstNonEmpty(selfResp.Data.DisplayName, selfResp.Data.Username, selfResp.Data.Email); n != "" {
			acctNames = []string{n}
		}
		return UnifiedSnapshot{
			Provider:     "new_api",
			AccountNames: acctNames,
			Scopes:       []string{"user:self:read"},
			Quota: &QuotaSnapshot{
				Balance:         bal,
				BalanceKnown:    true,
				Unit:            "USD",
				UsedMonth:       used,
				Limit:           roundMoney(bal + used),
				AccountDisabled: selfResp.Data.Status == 2,
			},
			AccountHint: &SyncedAccountHint{
				PresetKey:   "new_api",
				Platform:    hostTitle,
				Identifier:  ident,
				Category:    "api_platform",
				Ecosystem:   "domestic",
				Region:      "GLOBAL",
				SecurityURL: base,
			},
		}, true, nil
	}

	tryBilling := func() (UnifiedSnapshot, bool, error) {
		var subResp struct {
			AccountName  string  `json:"account_name"`
			HardLimitUSD float64 `json:"hard_limit_usd"`
			SoftLimitUSD float64 `json:"soft_limit_usd"`
			AccessUntil  int64   `json:"access_until"`
		}
		if _, _, bErr := doBearerGetJSON(ctx, a.HTTPClient, base+"/v1/dashboard/billing/subscription", tok, extra, &subResp); bErr != nil {
			return UnifiedSnapshot{}, false, bErr
		}

		now := time.Now().UTC()
		startDate := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
		endDate := now.AddDate(0, 0, 1).Format("2006-01-02")

		var usageUSD float64
		var usageResp struct {
			TotalUsage float64 `json:"total_usage"`
		}
		uURL := fmt.Sprintf("%s/v1/dashboard/billing/usage?start_date=%s&end_date=%s", base, startDate, endDate)
		if _, _, uErr := doBearerGetJSON(ctx, a.HTTPClient, uURL, tok, extra, &usageResp); uErr == nil {
			// OpenAI billing usage returns cents (100 = $1.00)
			usageUSD = roundMoney(usageResp.TotalUsage / 100.0)
		}

		// One API / New API uses 100000000 for unlimited token quota
		unlimited := subResp.HardLimitUSD >= 99999999
		var bal, limit float64
		balKnown := !unlimited && subResp.HardLimitUSD > 0
		if balKnown {
			limit = roundMoney(subResp.HardLimitUSD)
			bal = roundMoney(math.Max(0, subResp.HardLimitUSD-usageUSD))
		}
		var expDate string
		if subResp.AccessUntil > 0 {
			expDate = time.Unix(subResp.AccessUntil, 0).UTC().Format("2006-01-02")
		}
		var acctNames []string
		if subResp.AccountName != "" {
			acctNames = []string{subResp.AccountName}
		}

		return UnifiedSnapshot{
			Provider:     "new_api",
			AccountNames: acctNames,
			Scopes:       []string{"billing:subscription:read", "billing:usage:read"},
			Quota: &QuotaSnapshot{
				Balance:      bal,
				BalanceKnown: balKnown,
				Unit:         "USD",
				UsedMonth:    usageUSD,
				Limit:        limit,
				KeyExpiresAt: expDate,
			},
			AccountHint: &SyncedAccountHint{
				PresetKey:   "new_api",
				Platform:    hostTitle,
				Identifier:  subResp.AccountName,
				Category:    "api_platform",
				Ecosystem:   "domestic",
				Region:      "GLOBAL",
				SecurityURL: base,
			},
		}, true, nil
	}

	if uid != "" || !strings.HasPrefix(tok, "sk-") {
		if snap, ok, sErr := trySelf(); ok {
			return snap, nil
		} else if snapB, okB, _ := tryBilling(); okB {
			return snapB, nil
		} else {
			return UnifiedSnapshot{}, sErr
		}
	}

	if snapB, okB, bErr := tryBilling(); okB {
		return snapB, nil
	} else if snap, ok, _ := trySelf(); ok {
		return snap, nil
	} else {
		return UnifiedSnapshot{}, bErr
	}
}

// ============================================================================
// 6. Apify (/v2/users/me + /v2/users/me/limits)
// ============================================================================

type ApifyAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *ApifyAdapter) ProviderKey() string { return "apify" }

func (a *ApifyAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.apify.com/v2"
}

func (a *ApifyAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	tok := creds.Get("apiToken")
	if len(tok) < 10 || strings.ContainsAny(tok, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiToken": tok}, MaskSecret(tok), nil
}

func (a *ApifyAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	tok := clean.Get("apiToken")

	var meResp struct {
		Data struct {
			Username string `json:"username"`
			Email    string `json:"email"`
		} `json:"data"`
	}
	if _, _, err := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/users/me", tok, nil, &meResp); err != nil {
		return UnifiedSnapshot{}, err
	}

	var limResp struct {
		Data struct {
			Limits struct {
				MaxMonthlyUsageUSD float64 `json:"maxMonthlyUsageUsd"`
			} `json:"limits"`
			Current struct {
				MonthlyUsageUSD float64 `json:"monthlyUsageUsd"`
			} `json:"current"`
		} `json:"data"`
	}
	scopes := []string{"users:me:read"}
	var bal, limit, used float64
	var balKnown bool
	if _, _, lErr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/users/me/limits", tok, nil, &limResp); lErr == nil {
		scopes = append(scopes, "users:limits:read")
		limit = roundMoney(limResp.Data.Limits.MaxMonthlyUsageUSD)
		used = roundMoney(limResp.Data.Current.MonthlyUsageUSD)
		if limit > 0 {
			bal = roundMoney(math.Max(0, limit-used))
			balKnown = true
		}
	}

	ident := firstNonEmpty(meResp.Data.Email, meResp.Data.Username)
	var acctNames []string
	if n := firstNonEmpty(meResp.Data.Username, meResp.Data.Email); n != "" {
		acctNames = []string{n}
	}

	return UnifiedSnapshot{
		Provider:     "apify",
		AccountNames: acctNames,
		Scopes:       scopes,
		Quota: &QuotaSnapshot{
			Balance:      bal,
			BalanceKnown: balKnown,
			Unit:         "USD",
			UsedMonth:    used,
			Limit:        limit,
		},
		AccountHint: &SyncedAccountHint{
			PresetKey:   "apify",
			Platform:    "Apify",
			Identifier:  ident,
			Category:    "api_platform",
			Ecosystem:   "overseas",
			Region:      "US",
			SecurityURL: "https://console.apify.com/settings/integrations",
		},
	}, nil
}

// ============================================================================
// 7. Firecrawl (/v2/team/credit-usage)
// ============================================================================

type FirecrawlAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *FirecrawlAdapter) ProviderKey() string { return "firecrawl" }

func (a *FirecrawlAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.firecrawl.dev"
}

func (a *FirecrawlAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	key := creds.Get("apiKey")
	if len(key) < 8 || strings.ContainsAny(key, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiKey": key}, MaskSecret(key), nil
}

func (a *FirecrawlAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	key := clean.Get("apiKey")

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			RemainingCredits    *float64 `json:"remaining_credits"`
			RemainingCreditsAlt *float64 `json:"remainingCredits"`
			PlanCredits         *float64 `json:"plan_credits"`
			PlanCreditsAlt      *float64 `json:"planCredits"`
			BillingPeriodEnd    string   `json:"billing_period_end"`
		} `json:"data"`
	}
	code, _, err := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/v2/team/credit-usage", key, nil, &resp)
	if err != nil && code == http.StatusNotFound {
		_, _, err = doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/v1/team/credit-usage", key, nil, &resp)
	}
	if err != nil {
		return UnifiedSnapshot{}, err
	}

	var remaining, plan float64
	if resp.Data.RemainingCredits != nil {
		remaining = *resp.Data.RemainingCredits
	} else if resp.Data.RemainingCreditsAlt != nil {
		remaining = *resp.Data.RemainingCreditsAlt
	}
	if resp.Data.PlanCredits != nil {
		plan = *resp.Data.PlanCredits
	} else if resp.Data.PlanCreditsAlt != nil {
		plan = *resp.Data.PlanCreditsAlt
	}
	var used float64
	if plan > 0 && plan >= remaining {
		used = plan - remaining
	}

	return UnifiedSnapshot{
		Provider: "firecrawl",
		Scopes:   []string{"team:credit-usage:read"},
		Quota: &QuotaSnapshot{
			Balance:      roundMoney(remaining),
			BalanceKnown: true,
			Unit:         "credits",
			UsedMonth:    roundMoney(used),
			Limit:        roundMoney(plan),
			KeyExpiresAt: parseFlexibleDate(resp.Data.BillingPeriodEnd),
		},
		AccountHint: &SyncedAccountHint{
			PresetKey:   "firecrawl",
			Platform:    "Firecrawl",
			Category:    "api_platform",
			Ecosystem:   "overseas",
			Region:      "US",
			SecurityURL: "https://www.firecrawl.dev/app/api-keys",
		},
	}, nil
}

// ============================================================================
// 8. GitHub (/user security posture)
// ============================================================================

type GitHubAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *GitHubAdapter) ProviderKey() string { return "github" }

func (a *GitHubAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.github.com"
}

func (a *GitHubAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	tok := creds.Get("apiToken")
	if len(tok) < 10 || strings.ContainsAny(tok, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiToken": tok}, MaskSecret(tok), nil
}

func (a *GitHubAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	tok := clean.Get("apiToken")

	var userResp struct {
		Login                   string `json:"login"`
		Name                    string `json:"name"`
		Email                   string `json:"email"`
		TwoFactorAuthentication *bool  `json:"two_factor_authentication"`
		Plan                    *struct {
			Name string `json:"name"`
		} `json:"plan"`
	}
	_, hdrs, err := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/user", tok, map[string]string{
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}, &userResp)
	if err != nil {
		return UnifiedSnapshot{}, err
	}

	var scopes []string
	if hdrs != nil {
		for _, s := range strings.Split(hdrs.Get("X-OAuth-Scopes"), ",") {
			if cleanS := strings.TrimSpace(s); cleanS != "" {
				scopes = append(scopes, cleanS)
			}
		}
	}
	if len(scopes) == 0 {
		scopes = []string{"user:read"}
	}

	ident := firstNonEmpty(userResp.Login, userResp.Email)
	var acctNames []string
	if ident != "" {
		acctNames = []string{ident}
	}

	return UnifiedSnapshot{
		Provider:     "github",
		AccountNames: acctNames,
		Scopes:       scopes,
		Quota: &QuotaSnapshot{
			BalanceKnown:     false,
			TwoFactorEnabled: userResp.TwoFactorAuthentication,
		},
		AccountHint: &SyncedAccountHint{
			PresetKey:   "github",
			Platform:    "GitHub",
			Identifier:  ident,
			Category:    "dev_cloud",
			Ecosystem:   "overseas",
			Region:      "US",
			SecurityURL: "https://github.com/settings/security",
		},
	}, nil
}
