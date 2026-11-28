package cloudsync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Porkbun API v3
// ============================================================================

type PorkbunAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *PorkbunAdapter) ProviderKey() string { return "porkbun" }

func (a *PorkbunAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.porkbun.com/api/json/v3"
}

func (a *PorkbunAdapter) client() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	return http.DefaultClient
}

func (a *PorkbunAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	ak := creds.Get("apiKey")
	sk := creds.Get("secretApiKey")
	if len(ak) < 6 || len(sk) < 6 || strings.ContainsAny(ak+sk, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiKey": ak, "secretApiKey": sk}, MaskSecret(ak), nil
}

func (a *PorkbunAdapter) postJSON(ctx context.Context, path string, payload map[string]any, out any) (int, error) {
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL()+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := a.client().Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrUpstreamUnavail, err)
	}
	defer resp.Body.Close()

	body, err := readBoundedBody(resp.Body, 8<<20)
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return resp.StatusCode, ErrInvalidCredentials
	}
	if err := json.Unmarshal(body, out); err != nil {
		return resp.StatusCode, fmt.Errorf("Porkbun API (%s) 解析失败: %w", path, err)
	}
	return resp.StatusCode, nil
}

func (a *PorkbunAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	ak := clean.Get("apiKey")
	sk := clean.Get("secretApiKey")

	var pingResp struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		YourIP  string `json:"yourIp"`
	}
	code, err := a.postJSON(ctx, "/ping", map[string]any{"apikey": ak, "secretapikey": sk}, &pingResp)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	if !strings.EqualFold(pingResp.Status, "SUCCESS") {
		if code == 400 || strings.Contains(strings.ToLower(pingResp.Message), "key") || strings.Contains(strings.ToLower(pingResp.Message), "invalid") {
			return UnifiedSnapshot{}, ErrInvalidCredentials
		}
		return UnifiedSnapshot{}, fmt.Errorf("Porkbun 验证失败: %s", pingResp.Message)
	}

	var listResp struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Domains []struct {
			Domain       string `json:"domain"`
			Status       string `json:"status"`
			ExpireDate   string `json:"expireDate"`
			WhoisPrivacy any    `json:"whoisPrivacy"`
			AutoRenew    any    `json:"autoRenew"`
			SecurityLock any    `json:"securityLock"`
		} `json:"domains"`
	}
	if _, err := a.postJSON(ctx, "/domain/listAll", map[string]any{
		"apikey":        ak,
		"secretapikey":  sk,
		"start":         "0",
		"includeLabels": "yes",
	}, &listResp); err != nil {
		return UnifiedSnapshot{}, err
	}
	if !strings.EqualFold(listResp.Status, "SUCCESS") {
		return UnifiedSnapshot{}, fmt.Errorf("Porkbun 域名拉取失败: %s", listResp.Message)
	}

	snap := UnifiedSnapshot{
		Provider:  "porkbun",
		Scopes:    []string{"domain/listAll", "dns/retrieve"},
		Registrar: make(map[string]RegistrarDomainInfo),
	}

	truthyFlag := func(v any) bool {
		switch val := v.(type) {
		case bool:
			return val
		case float64:
			return val != 0
		case string:
			return val == "1" || strings.EqualFold(val, "true") || strings.EqualFold(val, "yes")
		default:
			return false
		}
	}

	for idx, dom := range listResp.Domains {
		name := strings.ToLower(strings.TrimSpace(dom.Domain))
		if name == "" {
			continue
		}
		exp := parseFlexibleDate(dom.ExpireDate)
		snap.Registrar[name] = RegistrarDomainInfo{
			Name:      name,
			ExpiresAt: exp,
			AutoRenew: truthyFlag(dom.AutoRenew),
			Privacy:   truthyFlag(dom.WhoisPrivacy),
			Locked:    truthyFlag(dom.SecurityLock),
		}

		// Best-effort DNS retrieve for first 30 domains if API Access is enabled on that domain
		var recs []SyncedDNSRecord
		if idx < 30 {
			var dnsResp struct {
				Status  string `json:"status"`
				Records []struct {
					ID      string `json:"id"`
					Name    string `json:"name"`
					Type    string `json:"type"`
					Content string `json:"content"`
					TTL     string `json:"ttl"`
				} `json:"records"`
			}
			if _, derr := a.postJSON(ctx, "/dns/retrieve/"+url.PathEscape(name), map[string]any{
				"apikey":       ak,
				"secretapikey": sk,
			}, &dnsResp); derr == nil && strings.EqualFold(dnsResp.Status, "SUCCESS") {
				for _, r := range dnsResp.Records {
					if r.Type == "NS" || r.Type == "SOA" {
						continue
					}
					ttl, _ := strconv.Atoi(r.TTL)
					recs = append(recs, SyncedDNSRecord{
						ID:      r.ID,
						Type:    r.Type,
						Name:    r.Name,
						Content: strings.Trim(r.Content, "."),
						TTL:     ttl,
					})
				}
			}
		}

		dnsProv := ""
		regOnly := len(recs) == 0
		if !regOnly {
			dnsProv = "Porkbun DNS"
		}
		snap.Zones = append(snap.Zones, ZoneSnapshot{
			ZoneID:           "porkbun:" + name,
			Name:             name,
			Status:           strings.ToLower(dom.Status),
			DNSProviderName:  dnsProv,
			ConsoleURL:       "https://porkbun.com/account/domainsSpeedy",
			DefaultPresetKey: "porkbun",
			Records:          recs,
			RegistrarOnly:    regOnly,
		})
	}
	return snap, nil
}

// ============================================================================
// 2. Spaceship API v1 (domains:read + dnsrecords:read)
// ============================================================================

type SpaceshipAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *SpaceshipAdapter) ProviderKey() string { return "spaceship" }

func (a *SpaceshipAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://spaceship.dev/api/v1"
}

func (a *SpaceshipAdapter) client() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	return http.DefaultClient
}

func (a *SpaceshipAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	ak := creds.Get("apiKey")
	as := creds.Get("apiSecret")
	if len(ak) < 6 || len(as) < 6 || strings.ContainsAny(ak+as, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiKey": ak, "apiSecret": as}, MaskSecret(ak), nil
}

func (a *SpaceshipAdapter) getJSON(ctx context.Context, ak, as, path string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL()+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("X-API-Key", ak)
	req.Header.Set("X-API-Secret", as)
	req.Header.Set("Accept", "application/json")

	resp, err := a.client().Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrUpstreamUnavail, err)
	}
	defer resp.Body.Close()

	body, err := readBoundedBody(resp.Body, 8<<20)
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return resp.StatusCode, ErrInvalidCredentials
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, fmt.Errorf("Spaceship API (%s) 返回状态 %d", path, resp.StatusCode)
	}
	return resp.StatusCode, json.Unmarshal(body, out)
}

func (a *SpaceshipAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	ak := clean.Get("apiKey")
	as := clean.Get("apiSecret")

	var domResp struct {
		Items []struct {
			Name              string `json:"name"`
			AutoRenew         bool   `json:"autoRenew"`
			ExpirationDate    string `json:"expirationDate"`
			LifecycleStatus   string `json:"lifecycleStatus"`
			PrivacyProtection struct {
				Level string `json:"level"`
			} `json:"privacyProtection"`
			Nameservers struct {
				Provider string   `json:"provider"`
				Hosts    []string `json:"hosts"`
			} `json:"nameservers"`
		} `json:"items"`
		Total int `json:"total"`
	}
	code, err := a.getJSON(ctx, ak, as, "/domains?take=100&skip=0", &domResp)
	if err != nil {
		if code == http.StatusForbidden {
			return UnifiedSnapshot{}, ErrInvalidCredentials
		}
		return UnifiedSnapshot{}, err
	}

	snap := UnifiedSnapshot{
		Provider:  "spaceship",
		Scopes:    []string{"domains:read"},
		Registrar: make(map[string]RegistrarDomainInfo),
	}
	dnsReadable := false

	for idx, item := range domResp.Items {
		name := strings.ToLower(strings.TrimSpace(item.Name))
		if name == "" {
			continue
		}
		snap.Registrar[name] = RegistrarDomainInfo{
			Name:      name,
			ExpiresAt: parseFlexibleDate(item.ExpirationDate),
			AutoRenew: item.AutoRenew,
			Privacy:   item.PrivacyProtection.Level != "" && !strings.EqualFold(item.PrivacyProtection.Level, "public"),
		}

		var recs []SyncedDNSRecord
		isBasicNS := strings.EqualFold(item.Nameservers.Provider, "basic")
		if isBasicNS && idx < 40 {
			var recResp struct {
				Items []struct {
					Type     string `json:"type"`
					Name     string `json:"name"`
					Address  string `json:"address"`
					Cname    string `json:"cname"`
					Exchange string `json:"exchange"`
					Value    string `json:"value"`
					TTL      int    `json:"ttl"`
				} `json:"items"`
			}
			if _, rerr := a.getJSON(ctx, ak, as, "/dns/records/"+url.PathEscape(name)+"?take=200&skip=0", &recResp); rerr == nil {
				dnsReadable = true
				for i, r := range recResp.Items {
					content := firstNonEmpty(r.Address, r.Cname, r.Exchange, r.Value)
					if content == "" {
						continue
					}
					fqdn := name
					if r.Name != "" && r.Name != "@" {
						fqdn = r.Name + "." + name
					}
					recs = append(recs, SyncedDNSRecord{
						ID:      fmt.Sprintf("%s-%d", r.Type, i),
						Type:    r.Type,
						Name:    fqdn,
						Content: strings.Trim(content, "."),
						TTL:     r.TTL,
					})
				}
			}
		}

		dnsProv := ""
		if isBasicNS {
			dnsProv = "Spaceship DNS"
		}
		snap.Zones = append(snap.Zones, ZoneSnapshot{
			ZoneID:           "spaceship:" + name,
			Name:             name,
			Status:           "active",
			NameServers:      item.Nameservers.Hosts,
			DNSProviderName:  dnsProv,
			ConsoleURL:       "https://www.spaceship.com/application/domain-list-application/",
			DefaultPresetKey: "spaceship",
			Records:          recs,
			RegistrarOnly:    !isBasicNS && len(recs) == 0,
		})
	}
	if dnsReadable {
		snap.Scopes = append(snap.Scopes, "dnsrecords:read")
	}
	return snap, nil
}

// ============================================================================
// 3. Vercel REST API (Domains + Projects)
// ============================================================================

type VercelAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *VercelAdapter) ProviderKey() string { return "vercel" }

func (a *VercelAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.vercel.com"
}

func (a *VercelAdapter) client() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	return http.DefaultClient
}

func (a *VercelAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	tok := creds.Get("apiToken")
	if len(tok) < 12 || strings.ContainsAny(tok, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	out := Credentials{"apiToken": tok}
	if team := creds.Get("teamId"); team != "" {
		out["teamId"] = team
	}
	return out, MaskSecret(tok), nil
}

func (a *VercelAdapter) getJSON(ctx context.Context, tok, teamID, path string, out any) (int, error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	fullURL := a.baseURL() + path
	if teamID != "" {
		fullURL += sep + "teamId=" + url.QueryEscape(teamID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")

	resp, err := a.client().Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrUpstreamUnavail, err)
	}
	defer resp.Body.Close()

	body, err := readBoundedBody(resp.Body, 8<<20)
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return resp.StatusCode, ErrInvalidCredentials
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, fmt.Errorf("Vercel API (%s) 返回状态 %d", path, resp.StatusCode)
	}
	return resp.StatusCode, json.Unmarshal(body, out)
}

func (a *VercelAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	tok := clean.Get("apiToken")
	teamID := clean.Get("teamId")

	snap := UnifiedSnapshot{
		Provider:  "vercel",
		Scopes:    []string{"domains:read", "projects:read"},
		Registrar: make(map[string]RegistrarDomainInfo),
	}

	if teamID != "" {
		var teamResp struct {
			Name string `json:"name"`
			Slug string `json:"slug"`
		}
		if _, err := a.getJSON(ctx, tok, teamID, "/v2/teams/"+url.PathEscape(teamID), &teamResp); err == nil {
			if n := firstNonEmpty(teamResp.Name, teamResp.Slug); n != "" {
				snap.AccountNames = []string{n}
			}
		}
	} else {
		var userResp struct {
			User struct {
				Username string `json:"username"`
				Email    string `json:"email"`
			} `json:"user"`
		}
		if _, err := a.getJSON(ctx, tok, "", "/v2/user", &userResp); err != nil {
			return UnifiedSnapshot{}, err
		}
		if n := firstNonEmpty(userResp.User.Username, userResp.User.Email); n != "" {
			snap.AccountNames = []string{n}
		}
	}

	var domResp struct {
		Domains []struct {
			ID          string   `json:"id"`
			Name        string   `json:"name"`
			ServiceType string   `json:"serviceType"`
			ExpiresAt   *int64   `json:"expiresAt"`
			Renew       bool     `json:"renew"`
			Nameservers []string `json:"nameservers"`
		} `json:"domains"`
	}
	if _, err := a.getJSON(ctx, tok, teamID, "/v5/domains?limit=100", &domResp); err != nil {
		return UnifiedSnapshot{}, err
	}

	for idx, d := range domResp.Domains {
		name := strings.ToLower(strings.TrimSpace(d.Name))
		if name == "" {
			continue
		}
		if d.ExpiresAt != nil && *d.ExpiresAt > 0 {
			snap.Registrar[name] = RegistrarDomainInfo{
				Name:      name,
				ExpiresAt: time.UnixMilli(*d.ExpiresAt).UTC().Format("2006-01-02"),
				AutoRenew: d.Renew,
				Privacy:   true,
			}
		}

		var recs []SyncedDNSRecord
		if idx < 35 {
			var recResp struct {
				Records []struct {
					ID    string `json:"id"`
					Name  string `json:"name"`
					Type  string `json:"type"`
					Value string `json:"value"`
					TTL   int    `json:"ttl"`
				} `json:"records"`
			}
			if _, rerr := a.getJSON(ctx, tok, teamID, "/v4/domains/"+url.PathEscape(name)+"/records?limit=100", &recResp); rerr == nil {
				for _, r := range recResp.Records {
					if r.Type == "NS" || r.Type == "SOA" {
						continue
					}
					fqdn := name
					if r.Name != "" && r.Name != "@" {
						fqdn = r.Name + "." + name
					}
					recs = append(recs, SyncedDNSRecord{
						ID:      r.ID,
						Type:    r.Type,
						Name:    fqdn,
						Content: strings.Trim(r.Value, "."),
						TTL:     r.TTL,
					})
				}
			}
		}

		snap.Zones = append(snap.Zones, ZoneSnapshot{
			ZoneID:           "vercel:" + firstNonEmpty(d.ID, name),
			Name:             name,
			Status:           "active",
			NameServers:      d.Nameservers,
			DNSProviderName:  "Vercel DNS",
			ConsoleURL:       "https://vercel.com/dashboard/domains",
			DefaultPresetKey: "vercel_domains",
			Records:          recs,
			RegistrarOnly:    len(recs) == 0 && !strings.EqualFold(d.ServiceType, "zeit.world"),
		})
	}

	var projResp struct {
		Projects []struct {
			Name    string `json:"name"`
			Targets map[string]struct {
				Alias []string `json:"alias"`
			} `json:"targets"`
		} `json:"projects"`
	}
	if _, perr := a.getJSON(ctx, tok, teamID, "/v9/projects?limit=100", &projResp); perr == nil {
		for _, p := range projResp.Projects {
			var aliases []string
			if prod, ok := p.Targets["production"]; ok {
				aliases = append(aliases, prod.Alias...)
			}
			if len(aliases) > 0 {
				snap.Pages = append(snap.Pages, SyncedPagesProject{
					Name:      p.Name,
					Subdomain: p.Name + ".vercel.app",
					Domains:   aliases,
				})
			}
		}
	}

	return snap, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

// ============================================================================
// 4. Dynadot API v3 (list_domain + get_account_info)
// ============================================================================

type DynadotAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *DynadotAdapter) ProviderKey() string { return "dynadot" }

func (a *DynadotAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.dynadot.com/api3.json"
}

func (a *DynadotAdapter) client() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	return http.DefaultClient
}

func (a *DynadotAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	key := creds.Get("apiKey")
	if len(key) < 8 || strings.ContainsAny(key, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiKey": key}, MaskSecret(key), nil
}

func parseDynadotEpochOrDate(v any) string {
	switch val := v.(type) {
	case float64:
		n := int64(val)
		if n > 1e11 {
			return time.UnixMilli(n).UTC().Format("2006-01-02")
		}
		if n > 0 {
			return time.Unix(n, 0).UTC().Format("2006-01-02")
		}
	case string:
		s := strings.TrimSpace(val)
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
			if n > 1e11 {
				return time.UnixMilli(n).UTC().Format("2006-01-02")
			}
			return time.Unix(n, 0).UTC().Format("2006-01-02")
		}
		return parseFlexibleDate(s)
	}
	return ""
}

func (a *DynadotAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	key := clean.Get("apiKey")

	q := url.Values{}
	q.Set("key", key)
	q.Set("command", "list_domain")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL()+"?"+q.Encode(), nil)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := a.client().Do(req)
	if err != nil {
		return UnifiedSnapshot{}, fmt.Errorf("%w: %v", ErrUpstreamUnavail, err)
	}
	defer resp.Body.Close()

	body, err := readBoundedBody(resp.Body, 8<<20)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}
	if resp.StatusCode >= 400 {
		return UnifiedSnapshot{}, fmt.Errorf("Dynadot API 返回状态 %d", resp.StatusCode)
	}

	var payload struct {
		Response *struct {
			ResponseCode any    `json:"ResponseCode"`
			Error        string `json:"Error"`
		} `json:"Response"`
		ListDomainInfoResponse *struct {
			ResponseCode any    `json:"ResponseCode"`
			Status       string `json:"Status"`
			Error        string `json:"Error"`
			MainDomains  []struct {
				Name               string `json:"Name"`
				Expiration         any    `json:"Expiration"`
				Locked             string `json:"Locked"`
				Privacy            string `json:"Privacy"`
				RenewOption        string `json:"RenewOption"`
				NameServerSettings struct {
					Type        string `json:"Type"`
					NameServers []struct {
						ServerName string `json:"ServerName"`
					} `json:"NameServers"`
				} `json:"NameServerSettings"`
			} `json:"MainDomains"`
		} `json:"ListDomainInfoResponse"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return UnifiedSnapshot{}, fmt.Errorf("Dynadot JSON 解析失败: %w", err)
	}

	if payload.Response != nil {
		codeFloat, _ := parseFlexibleFloat(payload.Response.ResponseCode)
		if codeFloat != 0 || payload.Response.Error != "" {
			lowerErr := strings.ToLower(payload.Response.Error)
			if strings.Contains(lowerErr, "key") || strings.Contains(lowerErr, "invalid") || strings.Contains(lowerErr, "ip") {
				if strings.Contains(lowerErr, "ip") {
					return UnifiedSnapshot{}, fmt.Errorf("Dynadot 拒绝当前服务器 IP 访问，请在 Dynadot API 设置中放行或关闭 IP 限制: %s", payload.Response.Error)
				}
				return UnifiedSnapshot{}, ErrInvalidCredentials
			}
			return UnifiedSnapshot{}, fmt.Errorf("Dynadot 返回错误: %s", payload.Response.Error)
		}
	}
	if payload.ListDomainInfoResponse == nil {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}
	if codeFloat, ok := parseFlexibleFloat(payload.ListDomainInfoResponse.ResponseCode); ok && codeFloat != 0 {
		lowerErr := strings.ToLower(payload.ListDomainInfoResponse.Error)
		if strings.Contains(lowerErr, "key") || strings.Contains(lowerErr, "invalid") {
			return UnifiedSnapshot{}, ErrInvalidCredentials
		}
		return UnifiedSnapshot{}, fmt.Errorf("Dynadot 域名查询错误: %s", payload.ListDomainInfoResponse.Error)
	}

	snap := UnifiedSnapshot{
		Provider:  "dynadot",
		Scopes:    []string{"list_domain"},
		Registrar: make(map[string]RegistrarDomainInfo),
	}

	for _, d := range payload.ListDomainInfoResponse.MainDomains {
		name := strings.ToLower(strings.TrimSpace(d.Name))
		if name == "" {
			continue
		}
		exp := parseDynadotEpochOrDate(d.Expiration)
		lowerRenew := strings.ToLower(strings.TrimSpace(d.RenewOption))
		lowerPriv := strings.ToLower(strings.TrimSpace(d.Privacy))
		snap.Registrar[name] = RegistrarDomainInfo{
			Name:      name,
			ExpiresAt: exp,
			AutoRenew: strings.Contains(lowerRenew, "auto"),
			Privacy:   lowerPriv != "" && lowerPriv != "none" && lowerPriv != "no",
			Locked:    strings.EqualFold(strings.TrimSpace(d.Locked), "yes"),
		}

		var nsList []string
		for _, ns := range d.NameServerSettings.NameServers {
			if s := strings.TrimSpace(ns.ServerName); s != "" {
				nsList = append(nsList, strings.ToLower(s))
			}
		}
		isDynadotDNS := strings.Contains(strings.ToLower(d.NameServerSettings.Type), "dynadot dns")
		dnsProv := ""
		if isDynadotDNS {
			dnsProv = "Dynadot DNS"
		}
		snap.Zones = append(snap.Zones, ZoneSnapshot{
			ZoneID:           "dynadot:" + name,
			Name:             name,
			Status:           "active",
			NameServers:      nsList,
			DNSProviderName:  dnsProv,
			ConsoleURL:       "https://www.dynadot.com/account/domain/name/server.html",
			DefaultPresetKey: "dynadot",
			RegistrarOnly:    !isDynadotDNS,
		})
	}

	// Optional account balance / info lookup
	aq := url.Values{}
	aq.Set("key", key)
	aq.Set("command", "account_info")
	if aReq, rErr := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL()+"?"+aq.Encode(), nil); rErr == nil {
		if aResp, dErr := a.client().Do(aReq); dErr == nil {
			aBody, _ := readBoundedBody(aResp.Body, 1<<20)
			_ = aResp.Body.Close()
			var acct struct {
				AccountInfoResponse *struct {
					AccountInfo *struct {
						Username       string `json:"Username"`
						AccountBalance string `json:"AccountBalance"`
					} `json:"AccountInfo"`
				} `json:"AccountInfoResponse"`
			}
			if json.Unmarshal(aBody, &acct) == nil && acct.AccountInfoResponse != nil && acct.AccountInfoResponse.AccountInfo != nil {
				u := strings.TrimSpace(acct.AccountInfoResponse.AccountInfo.Username)
				if u != "" {
					snap.AccountNames = []string{u}
				}
				if bal, ok := parseFlexibleFloat(acct.AccountInfoResponse.AccountInfo.AccountBalance); ok && bal > 0 {
					snap.Quota = &QuotaSnapshot{
						Balance:      roundMoney(bal),
						BalanceKnown: true,
						Unit:         "USD",
					}
				}
			}
		}
	}

	return snap, nil
}

// ============================================================================
// 5. NameSilo API v1 (listDomains + getDomainInfo + dnsListRecords + Balance)
// ============================================================================

type NameSiloAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *NameSiloAdapter) ProviderKey() string { return "namesilo" }

func (a *NameSiloAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://www.namesilo.com/api"
}

func (a *NameSiloAdapter) client() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	return http.DefaultClient
}

func (a *NameSiloAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	key := creds.Get("apiKey")
	if len(key) < 8 || strings.ContainsAny(key, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiKey": key}, MaskSecret(key), nil
}

func (a *NameSiloAdapter) callOp(ctx context.Context, key, op string, params map[string]string, out any) error {
	q := url.Values{}
	q.Set("version", "1")
	q.Set("type", "json")
	q.Set("key", key)
	for k, v := range params {
		q.Set(k, v)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL()+"/"+op+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := a.client().Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUpstreamUnavail, err)
	}
	defer resp.Body.Close()

	body, err := readBoundedBody(resp.Body, 8<<20)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ErrInvalidCredentials
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("NameSilo API (%s) 返回状态 %d", op, resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}

func extractNameSiloDomains(raw any) []string {
	var out []string
	addStr := func(v any) {
		switch s := v.(type) {
		case string:
			clean := strings.ToLower(strings.TrimSpace(s))
			if clean != "" && strings.Contains(clean, ".") {
				out = append(out, clean)
			}
		case map[string]any:
			if d, ok := s["domain"].(string); ok {
				clean := strings.ToLower(strings.TrimSpace(d))
				if clean != "" && strings.Contains(clean, ".") {
					out = append(out, clean)
				}
			} else if d, ok := s["#text"].(string); ok {
				clean := strings.ToLower(strings.TrimSpace(d))
				if clean != "" && strings.Contains(clean, ".") {
					out = append(out, clean)
				}
			}
		}
	}

	switch val := raw.(type) {
	case []any:
		for _, item := range val {
			addStr(item)
		}
	case map[string]any:
		if inner, ok := val["domain"]; ok {
			switch list := inner.(type) {
			case []any:
				for _, item := range list {
					addStr(item)
				}
			default:
				addStr(list)
			}
		}
	case string:
		addStr(val)
	}
	return out
}

func extractNameSiloStrings(raw any, subKey string) []string {
	var out []string
	push := func(v any) {
		switch s := v.(type) {
		case string:
			if c := strings.ToLower(strings.TrimSpace(s)); c != "" {
				out = append(out, c)
			}
		case map[string]any:
			if txt, ok := s["#text"].(string); ok && strings.TrimSpace(txt) != "" {
				out = append(out, strings.ToLower(strings.TrimSpace(txt)))
			} else if txt, ok := s[subKey].(string); ok && strings.TrimSpace(txt) != "" {
				out = append(out, strings.ToLower(strings.TrimSpace(txt)))
			}
		}
	}
	switch val := raw.(type) {
	case []any:
		for _, item := range val {
			push(item)
		}
	case map[string]any:
		if inner, ok := val[subKey]; ok {
			if arr, isArr := inner.([]any); isArr {
				for _, item := range arr {
					push(item)
				}
			} else {
				push(inner)
			}
		}
	case string:
		push(val)
	}
	return out
}

func nameSiloReplyCheck(code any, detail string) error {
	c, ok := parseFlexibleFloat(code)
	if !ok || c == 300 {
		return nil
	}
	if c == 109 || c == 110 || c == 112 || c == 113 {
		if c == 113 {
			return fmt.Errorf("NameSilo API 拒绝当前 IP 访问: %s", detail)
		}
		return ErrInvalidCredentials
	}
	return fmt.Errorf("NameSilo API 返回代码 %.0f: %s", c, detail)
}

func (a *NameSiloAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	key := clean.Get("apiKey")

	var listEnv struct {
		Reply struct {
			Code    any    `json:"code"`
			Detail  string `json:"detail"`
			Domains any    `json:"domains"`
		} `json:"reply"`
	}
	if err := a.callOp(ctx, key, "listDomains", nil, &listEnv); err != nil {
		return UnifiedSnapshot{}, err
	}
	if err := nameSiloReplyCheck(listEnv.Reply.Code, listEnv.Reply.Detail); err != nil {
		return UnifiedSnapshot{}, err
	}

	snap := UnifiedSnapshot{
		Provider:  "namesilo",
		Scopes:    []string{"listDomains", "getDomainInfo"},
		Registrar: make(map[string]RegistrarDomainInfo),
	}

	var balEnv struct {
		Reply struct {
			Code    any `json:"code"`
			Balance any `json:"balance"`
		} `json:"reply"`
	}
	if bErr := a.callOp(ctx, key, "getAccountBalance", nil, &balEnv); bErr == nil {
		if c, ok := parseFlexibleFloat(balEnv.Reply.Code); ok && c == 300 {
			if bal, bOK := parseFlexibleFloat(balEnv.Reply.Balance); bOK {
				snap.Scopes = append(snap.Scopes, "getAccountBalance")
				snap.Quota = &QuotaSnapshot{
					Balance:      roundMoney(bal),
					BalanceKnown: true,
					Unit:         "USD",
				}
				snap.AccountHint = &SyncedAccountHint{
					PresetKey:   "namesilo",
					Platform:    "NameSilo",
					Category:    "dev_cloud",
					Ecosystem:   "overseas",
					Region:      "US",
					SecurityURL: "https://www.namesilo.com/account_api.php",
				}
			}
		}
	}

	domains := extractNameSiloDomains(listEnv.Reply.Domains)
	yesFlag := func(v any) bool {
		switch val := v.(type) {
		case bool:
			return val
		case float64:
			return val != 0
		case string:
			s := strings.ToLower(strings.TrimSpace(val))
			return s == "yes" || s == "1" || s == "true"
		default:
			return false
		}
	}

	for idx, name := range domains {
		var nsList []string
		regOnly := true
		dnsProv := ""

		if idx < 40 {
			var infoEnv struct {
				Reply struct {
					Code        any    `json:"code"`
					Expires     string `json:"expires"`
					Status      string `json:"status"`
					Locked      any    `json:"locked"`
					Private     any    `json:"private"`
					AutoRenew   any    `json:"auto_renew"`
					Nameservers any    `json:"nameservers"`
				} `json:"reply"`
			}
			if iErr := a.callOp(ctx, key, "getDomainInfo", map[string]string{"domain": name}, &infoEnv); iErr == nil {
				if c, ok := parseFlexibleFloat(infoEnv.Reply.Code); ok && c == 300 {
					snap.Registrar[name] = RegistrarDomainInfo{
						Name:      name,
						ExpiresAt: parseFlexibleDate(infoEnv.Reply.Expires),
						AutoRenew: yesFlag(infoEnv.Reply.AutoRenew),
						Privacy:   yesFlag(infoEnv.Reply.Private),
						Locked:    yesFlag(infoEnv.Reply.Locked),
					}
					nsList = extractNameSiloStrings(infoEnv.Reply.Nameservers, "nameserver")
				}
			}
		}

		usesNameSiloDNS := false
		for _, ns := range nsList {
			if strings.Contains(ns, "dnsowl.com") || strings.Contains(ns, "namesilo.com") {
				usesNameSiloDNS = true
				break
			}
		}

		var recs []SyncedDNSRecord
		if usesNameSiloDNS && idx < 30 {
			var dnsEnv struct {
				Reply struct {
					Code           any `json:"code"`
					ResourceRecord any `json:"resource_record"`
				} `json:"reply"`
			}
			if dErr := a.callOp(ctx, key, "dnsListRecords", map[string]string{"domain": name}, &dnsEnv); dErr == nil {
				if c, ok := parseFlexibleFloat(dnsEnv.Reply.Code); ok && c == 300 {
					var rawRecs []map[string]any
					switch rr := dnsEnv.Reply.ResourceRecord.(type) {
					case []any:
						for _, item := range rr {
							if m, ok := item.(map[string]any); ok {
								rawRecs = append(rawRecs, m)
							}
						}
					case map[string]any:
						rawRecs = append(rawRecs, rr)
					}
					for _, m := range rawRecs {
						rType, _ := m["type"].(string)
						if rType == "" || rType == "NS" || rType == "SOA" {
							continue
						}
						rID, _ := m["record_id"].(string)
						host, _ := m["host"].(string)
						val, _ := m["value"].(string)
						ttlF, _ := parseFlexibleFloat(m["ttl"])
						fqdn := strings.TrimSpace(host)
						if fqdn == "" || fqdn == "@" {
							fqdn = name
						} else if !strings.HasSuffix(strings.ToLower(fqdn), "."+name) && !strings.EqualFold(fqdn, name) {
							fqdn = fqdn + "." + name
						}
						recs = append(recs, SyncedDNSRecord{
							ID:      rID,
							Type:    rType,
							Name:    fqdn,
							Content: strings.Trim(val, "."),
							TTL:     int(ttlF),
						})
					}
				}
			}
		}

		if usesNameSiloDNS || len(recs) > 0 {
			regOnly = false
			dnsProv = "NameSilo DNS"
		}

		snap.Zones = append(snap.Zones, ZoneSnapshot{
			ZoneID:           "namesilo:" + name,
			Name:             name,
			Status:           "active",
			NameServers:      nsList,
			DNSProviderName:  dnsProv,
			ConsoleURL:       "https://www.namesilo.com/account_domains.php",
			DefaultPresetKey: "namesilo",
			Records:          recs,
			RegistrarOnly:    regOnly,
		})
	}

	return snap, nil
}
