package cloudsync

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

type TailscaleAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *TailscaleAdapter) ProviderKey() string { return "tailscale" }

func (a *TailscaleAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.tailscale.com"
}

func (a *TailscaleAdapter) client() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	return http.DefaultClient
}

func (a *TailscaleAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	clientID := creds.Get("clientId")
	secret := creds.Get("clientSecret")
	if secret == "" {
		secret = creds.Get("apiToken")
	}
	if len(secret) < 8 || strings.ContainsAny(secret, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	out := Credentials{"clientSecret": secret}
	if clientID != "" {
		out["clientId"] = clientID
		return out, MaskSecret(clientID), nil
	}
	return out, MaskSecret(secret), nil
}

func (a *TailscaleAdapter) obtainBearer(ctx context.Context, creds Credentials) (string, []string, error) {
	clientID := creds.Get("clientId")
	secret := creds.Get("clientSecret")
	if clientID == "" {
		return secret, []string{"api_key"}, nil
	}

	form := url.Values{}
	form.Set("client_id", clientID)
	form.Set("client_secret", secret)
	form.Set("grant_type", "client_credentials")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL()+"/api/v2/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := a.client().Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrUpstreamUnavail, err)
	}
	defer resp.Body.Close()

	body, err := readBoundedBody(resp.Body, 1<<20)
	if err != nil {
		return "", nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusBadRequest {
		return "", nil, ErrInvalidCredentials
	}
	if resp.StatusCode >= 400 {
		return "", nil, fmt.Errorf("Tailscale OAuth 返回异常状态 %d", resp.StatusCode)
	}

	var tokResp struct {
		AccessToken string `json:"access_token"`
		Scope       string `json:"scope"`
	}
	if err := json.Unmarshal(body, &tokResp); err != nil || strings.TrimSpace(tokResp.AccessToken) == "" {
		return "", nil, ErrInvalidCredentials
	}
	scopes := strings.Fields(tokResp.Scope)
	if len(scopes) == 0 {
		scopes = []string{"devices:core:read"}
	}
	return tokResp.AccessToken, scopes, nil
}

func (a *TailscaleAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	cleanCreds, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	bearer, scopes, err := a.obtainBearer(ctx, cleanCreds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL()+"/api/v2/tailnet/-/devices", nil)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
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
		return UnifiedSnapshot{}, fmt.Errorf("Tailscale API 返回状态 %d", resp.StatusCode)
	}

	var payload struct {
		Devices []struct {
			ID            string   `json:"id"`
			NodeID        string   `json:"nodeId"`
			Name          string   `json:"name"`
			Hostname      string   `json:"hostname"`
			OS            string   `json:"os"`
			ClientVersion string   `json:"clientVersion"`
			Addresses     []string `json:"addresses"`
			LastSeen      string   `json:"lastSeen"`
			Tags          []string `json:"tags"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return UnifiedSnapshot{}, fmt.Errorf("解析 Tailscale 设备列表失败: %w", err)
	}

	snap := UnifiedSnapshot{
		Provider: "tailscale",
		Scopes:   scopes,
	}

	var tailnetSuffix string
	for _, dev := range payload.Devices {
		extID := strings.TrimSpace(dev.NodeID)
		if extID == "" {
			extID = strings.TrimSpace(dev.ID)
		}
		fqdn := strings.Trim(strings.TrimSpace(dev.Name), ".")
		if tailnetSuffix == "" && strings.Contains(fqdn, ".") {
			parts := strings.SplitN(fqdn, ".", 2)
			if len(parts) == 2 && parts[1] != "" {
				tailnetSuffix = parts[1]
			}
		}

		host := strings.TrimSpace(dev.Hostname)
		if host == "" && fqdn != "" {
			host = strings.Split(fqdn, ".")[0]
		}
		if host == "" {
			host = "tailscale-node"
		}

		var v4, v6 string
		for _, rawAddr := range dev.Addresses {
			if parsed, perr := netip.ParseAddr(strings.TrimSpace(rawAddr)); perr == nil {
				if parsed.Is4() && v4 == "" {
					v4 = parsed.String()
				} else if parsed.Is6() && v6 == "" {
					v6 = parsed.String()
				}
			}
		}

		arch := "amd64"
		lowerOS := strings.ToLower(dev.OS)
		if strings.Contains(lowerOS, "ios") || strings.Contains(lowerOS, "android") || strings.Contains(lowerOS, "macos") || strings.Contains(lowerOS, "darwin") {
			arch = "arm64"
		}

		presetKey := ""
		kind := "homelab"
		switch {
		case strings.Contains(lowerOS, "macos") || strings.Contains(lowerOS, "darwin"):
			presetKey = "mac_mini"
		case strings.Contains(lowerOS, "synology"):
			presetKey = "synology"
			kind = "nas"
		case strings.Contains(lowerOS, "unraid"):
			presetKey = "unraid"
			kind = "nas"
		case strings.Contains(lowerOS, "linux"):
			kind = "vps"
		}

		tags := []string{"Tailscale"}
		for _, t := range dev.Tags {
			clean := strings.TrimPrefix(strings.TrimSpace(t), "tag:")
			if clean != "" && len(tags) < 10 {
				tags = append(tags, clean)
			}
		}

		srvHostname := fqdn
		if srvHostname == "" {
			srvHostname = host
		}

		snap.Servers = append(snap.Servers, SyncedServer{
			ExternalID:   "ts:" + extID,
			PresetKey:    presetKey,
			Name:         host,
			Hostname:     srvHostname,
			ProviderName: "Tailscale",
			Kind:         kind,
			Status:       "active",
			Region:       "US",
			OS:           dev.OS,
			Arch:         arch,
			TrafficRule:  "unlimited",
			PrivateIP:    v4,
			SSHPort:      22,
			ConsoleURL:   "https://login.tailscale.com/admin/machines",
			Tags:         tags,
			Meta: ServerProviderMeta{
				Provider:      "tailscale",
				ExternalID:    extID,
				LastSeenAt:    dev.LastSeen,
				ClientVersion: dev.ClientVersion,
			},
		})

		if v4 != "" {
			snap.IPs = append(snap.IPs, SyncedIP{
				ExternalID:     "ts-ip4:" + extID,
				PresetKey:      "tailscale",
				Address:        v4,
				NetworkScope:   "overlay_private",
				Category:       "overlay_mesh",
				ProviderName:   "Tailscale",
				Label:          host + " (Tailnet)",
				Region:         "US",
				ASNType:        "isp",
				OriginType:     "native",
				Role:           "overlay",
				Status:         "active",
				RiskLevel:      "clean",
				HostExternalID: "ts:" + extID,
				HostLabel:      host,
				ConsoleURL:     "https://login.tailscale.com/admin/machines",
				Tags:           []string{"Tailscale", "MagicDNS"},
			})
		}
	}

	if tailnetSuffix != "" {
		snap.AccountNames = []string{tailnetSuffix}
	}
	return snap, nil
}

// ============================================================================
// ZeroTier Central API v1 (Networks + Authorized Overlay Members)
// ============================================================================

type ZeroTierAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *ZeroTierAdapter) ProviderKey() string { return "zerotier" }

func (a *ZeroTierAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.zerotier.com/api/v1"
}

func (a *ZeroTierAdapter) client() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	return http.DefaultClient
}

func (a *ZeroTierAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	tok := creds.Get("apiToken")
	if len(tok) < 12 || strings.ContainsAny(tok, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	out := Credentials{"apiToken": tok}
	if nid := creds.Get("networkId"); nid != "" {
		if strings.ContainsAny(nid, " \t\r\n/") {
			return nil, "", ErrInvalidCredentials
		}
		out["networkId"] = nid
	}
	return out, MaskSecret(tok), nil
}

func (a *ZeroTierAdapter) getJSON(ctx context.Context, tok, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL()+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "token "+tok)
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
		return fmt.Errorf("ZeroTier Central API (%s) 返回状态 %d", path, resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}

func (a *ZeroTierAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	tok := clean.Get("apiToken")
	explicitNetID := clean.Get("networkId")

	type ztNetwork struct {
		ID     string `json:"id"`
		Config struct {
			Name string `json:"name"`
		} `json:"config"`
	}

	var networks []ztNetwork
	if explicitNetID != "" {
		var single ztNetwork
		if err := a.getJSON(ctx, tok, "/network/"+url.PathEscape(explicitNetID), &single); err != nil {
			return UnifiedSnapshot{}, err
		}
		if single.ID == "" {
			single.ID = explicitNetID
		}
		networks = []ztNetwork{single}
	} else {
		if err := a.getJSON(ctx, tok, "/network", &networks); err != nil {
			return UnifiedSnapshot{}, err
		}
	}

	snap := UnifiedSnapshot{
		Provider: "zerotier",
		Scopes:   []string{"network:read", "member:read"},
	}

	seenNode := make(map[string]bool)
	for idx, netw := range networks {
		if idx >= 20 || strings.TrimSpace(netw.ID) == "" {
			continue
		}
		netLabel := firstNonEmpty(netw.Config.Name, netw.ID)
		if len(snap.AccountNames) < 4 {
			snap.AccountNames = append(snap.AccountNames, netLabel)
		}

		var members []struct {
			ID            string `json:"id"`
			NodeID        string `json:"nodeId"`
			Name          string `json:"name"`
			Description   string `json:"description"`
			LastOnline    int64  `json:"lastOnline"`
			LastSeen      int64  `json:"lastSeen"`
			ClientVersion string `json:"clientVersion"`
			Config        struct {
				Authorized    bool     `json:"authorized"`
				IPAssignments []string `json:"ipAssignments"`
			} `json:"config"`
		}
		if err := a.getJSON(ctx, tok, "/network/"+url.PathEscape(netw.ID)+"/member", &members); err != nil {
			continue
		}

		consoleURL := "https://my.zerotier.com/network/" + url.PathEscape(netw.ID)
		for _, m := range members {
			if !m.Config.Authorized {
				continue
			}
			nodeID := strings.TrimSpace(m.NodeID)
			if nodeID == "" {
				nodeID = strings.TrimSpace(m.ID)
			}
			if nodeID == "" {
				continue
			}
			host := firstNonEmpty(m.Name, m.Description, "zt-"+nodeID)
			var v4 string
			for _, rawIP := range m.Config.IPAssignments {
				cand := strings.TrimSpace(rawIP)
				if pfx, perr := netip.ParsePrefix(cand); perr == nil {
					cand = pfx.Addr().String()
				}
				if addr, perr := netip.ParseAddr(cand); perr == nil && addr.Is4() && v4 == "" {
					v4 = addr.String()
				}
			}

			var lastSeenISO string
			tsMs := m.LastSeen
			if tsMs <= 0 {
				tsMs = m.LastOnline
			}
			if tsMs > 0 {
				lastSeenISO = time.UnixMilli(tsMs).UTC().Format(time.RFC3339)
			}

			srvExtID := "zt:" + nodeID
			if !seenNode[nodeID] {
				seenNode[nodeID] = true
				snap.Servers = append(snap.Servers, SyncedServer{
					ExternalID:   srvExtID,
					Name:         host,
					Hostname:     host,
					ProviderName: "ZeroTier",
					Kind:         "homelab",
					Status:       "active",
					Region:       "US",
					Arch:         "amd64",
					TrafficRule:  "unlimited",
					PrivateIP:    v4,
					SSHPort:      22,
					ConsoleURL:   consoleURL,
					Tags:         []string{"ZeroTier", netLabel},
					Meta: ServerProviderMeta{
						Provider:      "zerotier",
						ExternalID:    nodeID,
						LastSeenAt:    lastSeenISO,
						ClientVersion: m.ClientVersion,
					},
				})
			}

			if v4 != "" {
				snap.IPs = append(snap.IPs, SyncedIP{
					ExternalID:     fmt.Sprintf("zt-ip4:%s:%s", netw.ID, nodeID),
					PresetKey:      "zerotier",
					Address:        v4,
					NetworkScope:   "overlay_private",
					Category:       "overlay_mesh",
					ProviderName:   "ZeroTier",
					Label:          fmt.Sprintf("%s (%s)", host, netLabel),
					Region:         "US",
					ASNType:        "private",
					OriginType:     "native",
					Role:           "overlay",
					Status:         "active",
					RiskLevel:      "clean",
					HostExternalID: srvExtID,
					HostLabel:      host,
					ConsoleURL:     consoleURL,
					Tags:           []string{"ZeroTier", netLabel},
				})
			}
		}
	}

	return snap, nil
}
