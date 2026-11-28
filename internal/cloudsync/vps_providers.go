package cloudsync

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Hetzner Cloud (Read-Only Project Token)
// ============================================================================

type HetznerAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *HetznerAdapter) ProviderKey() string { return "hetzner" }

func (a *HetznerAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.hetzner.cloud/v1"
}

func (a *HetznerAdapter) client() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	return http.DefaultClient
}

func (a *HetznerAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	tok := creds.Get("apiToken")
	if len(tok) < 16 || strings.ContainsAny(tok, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiToken": tok}, MaskSecret(tok), nil
}

func (a *HetznerAdapter) getJSON(ctx context.Context, token, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL()+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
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
		return fmt.Errorf("Hetzner Cloud API (%s) 返回状态 %d", path, resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}

func (a *HetznerAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	tok := clean.Get("apiToken")

	var srvPayload struct {
		Servers []struct {
			ID        int64  `json:"id"`
			Name      string `json:"name"`
			Status    string `json:"status"`
			PublicNet struct {
				IPv4 struct {
					IP string `json:"ip"`
				} `json:"ipv4"`
				IPv6 struct {
					IP string `json:"ip"`
				} `json:"ipv6"`
			} `json:"public_net"`
			PrivateNet []struct {
				IP string `json:"ip"`
			} `json:"private_net"`
			ServerType struct {
				Name         string  `json:"name"`
				Description  string  `json:"description"`
				Cores        int64   `json:"cores"`
				Memory       float64 `json:"memory"`
				Disk         int64   `json:"disk"`
				Architecture string  `json:"architecture"`
			} `json:"server_type"`
			Datacenter struct {
				Name     string `json:"name"`
				Location struct {
					Name    string `json:"name"`
					Country string `json:"country"`
					City    string `json:"city"`
				} `json:"location"`
			} `json:"datacenter"`
			Image *struct {
				Description string `json:"description"`
				Name        string `json:"name"`
				OSFlavor    string `json:"os_flavor"`
			} `json:"image"`
			IngoingTraffic  int64 `json:"ingoing_traffic"`
			OutgoingTraffic int64 `json:"outgoing_traffic"`
			IncludedTraffic int64 `json:"included_traffic"`
		} `json:"servers"`
	}
	if err := a.getJSON(ctx, tok, "/servers?per_page=50", &srvPayload); err != nil {
		return UnifiedSnapshot{}, err
	}

	snap := UnifiedSnapshot{
		Provider: "hetzner",
		Scopes:   []string{"servers:read", "ips:read"},
	}

	for _, s := range srvPayload.Servers {
		extID := fmt.Sprintf("hz:%d", s.ID)
		region := normalizeRegionCode(s.Datacenter.Location.Country)
		if s.Datacenter.Location.Country == "" {
			region = normalizeRegionCode(s.Datacenter.Name)
		}
		arch := "amd64"
		if strings.Contains(strings.ToLower(s.ServerType.Architecture), "arm") {
			arch = "arm64"
		}
		osName := ""
		if s.Image != nil {
			osName = strings.TrimSpace(s.Image.Description)
			if osName == "" {
				osName = strings.TrimSpace(s.Image.Name)
			}
		}
		status := "active"
		if s.Status == "off" || s.Status == "stopping" {
			status = "standby"
		}

		v4 := strings.TrimSpace(s.PublicNet.IPv4.IP)
		v6 := strings.TrimSpace(s.PublicNet.IPv6.IP)
		if pfx, perr := netip.ParsePrefix(v6); perr == nil {
			// Hetzner returns /64 subnet like 2a01:4f8:..::/64; canonical ::1 host
			v6 = strings.TrimSuffix(pfx.Addr().String(), "::") + "::1"
			if _, aerr := netip.ParseAddr(v6); aerr != nil {
				v6 = pfx.Addr().String()
			}
		}
		var privIP string
		if len(s.PrivateNet) > 0 {
			privIP = strings.TrimSpace(s.PrivateNet[0].IP)
		}

		var trafficGB int64
		if s.IncludedTraffic > 0 {
			trafficGB = s.IncludedTraffic / (1024 * 1024 * 1024)
		}

		snap.Servers = append(snap.Servers, SyncedServer{
			ExternalID:      extID,
			PresetKey:       "hetzner",
			Name:            s.Name,
			Hostname:        s.Name,
			ProviderName:    "Hetzner",
			Kind:            "vps",
			Status:          status,
			Region:          region,
			Datacenter:      s.Datacenter.Name,
			OS:              osName,
			Arch:            arch,
			CPUCores:        s.ServerType.Cores,
			MemoryMB:        int64(math.Round(s.ServerType.Memory * 1024)),
			DiskGB:          s.ServerType.Disk,
			DiskType:        "nvme",
			TrafficGB:       trafficGB,
			TrafficRule:     "out",
			TrafficResetDay: 1,
			IPv4:            v4,
			IPv6:            v6,
			PrivateIP:       privIP,
			SSHPort:         22,
			ConsoleURL:      "https://console.hetzner.cloud/",
			Tags:            []string{"Hetzner", strings.ToUpper(s.ServerType.Name)},
			Meta: ServerProviderMeta{
				Provider:          "hetzner",
				ExternalID:        strconv.FormatInt(s.ID, 10),
				Plan:              s.ServerType.Name,
				TrafficUsedBytes:  s.OutgoingTraffic,
				TrafficTotalBytes: s.IncludedTraffic,
			},
		})

		if v4 != "" {
			snap.IPs = append(snap.IPs, SyncedIP{
				ExternalID:     fmt.Sprintf("hz-ip4:%d", s.ID),
				PresetKey:      "hetzner",
				Address:        v4,
				NetworkScope:   "overseas_exit",
				Category:       "cloud_vps",
				ProviderName:   "Hetzner",
				Label:          s.Name,
				Region:         region,
				City:           s.Datacenter.Location.City,
				ASNType:        "hosting",
				OriginType:     "native",
				Role:           "primary",
				Status:         "active",
				RiskLevel:      "unassessed",
				HostExternalID: extID,
				HostLabel:      s.Name,
				ConsoleURL:     "https://console.hetzner.cloud/",
				Tags:           []string{"Hetzner"},
			})
		}
	}

	var floatPayload struct {
		FloatingIPs []struct {
			ID           int64  `json:"id"`
			IP           string `json:"ip"`
			Name         string `json:"name"`
			Description  string `json:"description"`
			Server       *int64 `json:"server"`
			HomeLocation struct {
				Country string `json:"country"`
				City    string `json:"city"`
			} `json:"home_location"`
		} `json:"floating_ips"`
	}
	if err := a.getJSON(ctx, tok, "/floating_ips?per_page=50", &floatPayload); err == nil {
		for _, fip := range floatPayload.FloatingIPs {
			addr := strings.TrimSpace(fip.IP)
			if pfx, perr := netip.ParsePrefix(addr); perr == nil {
				addr = pfx.Addr().String()
			}
			if addr == "" {
				continue
			}
			var hostExt string
			if fip.Server != nil {
				hostExt = fmt.Sprintf("hz:%d", *fip.Server)
			}
			label := strings.TrimSpace(fip.Name)
			if label == "" {
				label = strings.TrimSpace(fip.Description)
			}
			snap.IPs = append(snap.IPs, SyncedIP{
				ExternalID:     fmt.Sprintf("hz-fip:%d", fip.ID),
				PresetKey:      "hetzner",
				Address:        addr,
				NetworkScope:   "overseas_exit",
				Category:       "dedicated_ip",
				ProviderName:   "Hetzner",
				Label:          label,
				Region:         normalizeRegionCode(fip.HomeLocation.Country),
				City:           fip.HomeLocation.City,
				ASNType:        "hosting",
				OriginType:     "native",
				Role:           "dedicated",
				Status:         "active",
				RiskLevel:      "unassessed",
				HostExternalID: hostExt,
				ConsoleURL:     "https://console.hetzner.cloud/",
				Tags:           []string{"Hetzner", "Floating IP"},
			})
		}
	}

	return snap, nil
}

// ============================================================================
// 2. DigitalOcean (Scoped Read-Only Personal Access Token)
// ============================================================================

type DigitalOceanAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *DigitalOceanAdapter) ProviderKey() string { return "digitalocean" }

func (a *DigitalOceanAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.digitalocean.com/v2"
}

func (a *DigitalOceanAdapter) client() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	return http.DefaultClient
}

func (a *DigitalOceanAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	tok := creds.Get("apiToken")
	if len(tok) < 16 || strings.ContainsAny(tok, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiToken": tok}, MaskSecret(tok), nil
}

func (a *DigitalOceanAdapter) getJSON(ctx context.Context, token, path string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL()+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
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
		return resp.StatusCode, fmt.Errorf("DigitalOcean API (%s) 返回状态 %d", path, resp.StatusCode)
	}
	return resp.StatusCode, json.Unmarshal(body, out)
}

func (a *DigitalOceanAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	tok := clean.Get("apiToken")

	snap := UnifiedSnapshot{Provider: "digitalocean"}
	var anyPermitted bool

	var acctPayload struct {
		Account struct {
			Email string `json:"email"`
			Team  *struct {
				Name string `json:"name"`
			} `json:"team"`
		} `json:"account"`
	}
	if code, aerr := a.getJSON(ctx, tok, "/account", &acctPayload); aerr == nil {
		anyPermitted = true
		if acctPayload.Account.Team != nil && acctPayload.Account.Team.Name != "" {
			snap.AccountNames = []string{acctPayload.Account.Team.Name}
		} else if acctPayload.Account.Email != "" {
			snap.AccountNames = []string{acctPayload.Account.Email}
		}
	} else if code == http.StatusUnauthorized {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}

	var dropPayload struct {
		Droplets []struct {
			ID       int64    `json:"id"`
			Name     string   `json:"name"`
			Memory   int64    `json:"memory"`
			Vcpus    int64    `json:"vcpus"`
			Disk     int64    `json:"disk"`
			Status   string   `json:"status"`
			SizeSlug string   `json:"size_slug"`
			Tags     []string `json:"tags"`
			Image    struct {
				Distribution string `json:"distribution"`
				Name         string `json:"name"`
			} `json:"image"`
			Region struct {
				Slug string `json:"slug"`
				Name string `json:"name"`
			} `json:"region"`
			Size struct {
				Transfer float64 `json:"transfer"`
			} `json:"size"`
			Networks struct {
				V4 []struct {
					IPAddress string `json:"ip_address"`
					Type      string `json:"type"`
				} `json:"v4"`
				V6 []struct {
					IPAddress string `json:"ip_address"`
					Type      string `json:"type"`
				} `json:"v6"`
			} `json:"networks"`
		} `json:"droplets"`
	}
	if code, derr := a.getJSON(ctx, tok, "/droplets?per_page=100", &dropPayload); derr == nil {
		anyPermitted = true
		snap.Scopes = append(snap.Scopes, "droplet:read")
		for _, d := range dropPayload.Droplets {
			extID := fmt.Sprintf("do:%d", d.ID)
			var pubV4, privV4, pubV6 string
			for _, n := range d.Networks.V4 {
				if n.Type == "public" && pubV4 == "" {
					pubV4 = n.IPAddress
				} else if n.Type == "private" && privV4 == "" {
					privV4 = n.IPAddress
				}
			}
			for _, n := range d.Networks.V6 {
				if n.Type == "public" && pubV6 == "" {
					pubV6 = n.IPAddress
				}
			}
			region := normalizeRegionCode(d.Region.Slug)
			status := "active"
			if d.Status == "off" {
				status = "standby"
			}
			osLabel := strings.TrimSpace(d.Image.Distribution + " " + d.Image.Name)
			trafficGB := int64(math.Round(d.Size.Transfer * 1024))

			snap.Servers = append(snap.Servers, SyncedServer{
				ExternalID:      extID,
				PresetKey:       "digitalocean",
				Name:            d.Name,
				Hostname:        d.Name,
				ProviderName:    "DigitalOcean",
				Kind:            "vps",
				Status:          status,
				Region:          region,
				Datacenter:      d.Region.Slug,
				OS:              osLabel,
				Arch:            "amd64",
				CPUCores:        d.Vcpus,
				MemoryMB:        d.Memory,
				DiskGB:          d.Disk,
				DiskType:        "ssd",
				TrafficGB:       trafficGB,
				TrafficRule:     "out",
				TrafficResetDay: 1,
				IPv4:            pubV4,
				IPv6:            pubV6,
				PrivateIP:       privV4,
				SSHPort:         22,
				ConsoleURL:      fmt.Sprintf("https://cloud.digitalocean.com/droplets/%d", d.ID),
				Tags:            append([]string{"DigitalOcean"}, d.Tags...),
				Meta: ServerProviderMeta{
					Provider:   "digitalocean",
					ExternalID: strconv.FormatInt(d.ID, 10),
					Plan:       d.SizeSlug,
				},
			})
			if pubV4 != "" {
				snap.IPs = append(snap.IPs, SyncedIP{
					ExternalID:     fmt.Sprintf("do-ip4:%d", d.ID),
					PresetKey:      "digitalocean",
					Address:        pubV4,
					NetworkScope:   "overseas_exit",
					Category:       "cloud_vps",
					ProviderName:   "DigitalOcean",
					Label:          d.Name,
					Region:         region,
					City:           d.Region.Name,
					ASNType:        "hosting",
					OriginType:     "native",
					Role:           "primary",
					Status:         "active",
					RiskLevel:      "unassessed",
					HostExternalID: extID,
					HostLabel:      d.Name,
					ConsoleURL:     fmt.Sprintf("https://cloud.digitalocean.com/droplets/%d", d.ID),
					Tags:           []string{"DigitalOcean"},
				})
			}
		}
	} else if code == http.StatusUnauthorized {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}

	var domPayload struct {
		Domains []struct {
			Name string `json:"name"`
			TTL  int    `json:"ttl"`
		} `json:"domains"`
	}
	if code, zerr := a.getJSON(ctx, tok, "/domains?per_page=100", &domPayload); zerr == nil {
		anyPermitted = true
		snap.Scopes = append(snap.Scopes, "domain:read")
		for _, dom := range domPayload.Domains {
			var recPayload struct {
				DomainRecords []struct {
					ID   int64  `json:"id"`
					Type string `json:"type"`
					Name string `json:"name"`
					Data string `json:"data"`
					TTL  int    `json:"ttl"`
				} `json:"domain_records"`
			}
			var recs []SyncedDNSRecord
			if _, rerr := a.getJSON(ctx, tok, "/domains/"+url.PathEscape(dom.Name)+"/records?per_page=100", &recPayload); rerr == nil {
				for _, r := range recPayload.DomainRecords {
					if r.Type == "SOA" || r.Type == "NS" {
						continue
					}
					fqdn := dom.Name
					if r.Name != "" && r.Name != "@" {
						fqdn = r.Name + "." + dom.Name
					}
					recs = append(recs, SyncedDNSRecord{
						ID:      strconv.FormatInt(r.ID, 10),
						Type:    r.Type,
						Name:    fqdn,
						Content: strings.Trim(r.Data, "."),
						TTL:     r.TTL,
					})
				}
			}
			snap.Zones = append(snap.Zones, ZoneSnapshot{
				ZoneID:           "do:" + dom.Name,
				Name:             dom.Name,
				Status:           "active",
				DNSProviderName:  "DigitalOcean DNS",
				ConsoleURL:       "https://cloud.digitalocean.com/networking/domains/" + dom.Name,
				DefaultPresetKey: "digitalocean_dns",
				Records:          recs,
			})
		}
	} else if code == http.StatusUnauthorized {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}

	if !anyPermitted {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}
	return snap, nil
}

// ============================================================================
// 3. BandwagonHost KiwiVM (VEID + API Key)
// ============================================================================

type BandwagonAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *BandwagonAdapter) ProviderKey() string { return "bandwagon" }

func (a *BandwagonAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.64clouds.com/v1"
}

func (a *BandwagonAdapter) client() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	return http.DefaultClient
}

func (a *BandwagonAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	veid := creds.Get("veid")
	apiKey := creds.Get("apiKey")
	if veid == "" || len(apiKey) < 8 || strings.ContainsAny(veid+apiKey, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"veid": veid, "apiKey": apiKey}, "VEID:" + veid, nil
}

func (a *BandwagonAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	q := url.Values{}
	q.Set("veid", clean.Get("veid"))
	q.Set("api_key", clean.Get("apiKey"))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL()+"/getLiveServiceInfo?"+q.Encode(), nil)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := a.client().Do(req)
	if err != nil {
		return UnifiedSnapshot{}, fmt.Errorf("%w: %v", ErrUpstreamUnavail, err)
	}
	defer resp.Body.Close()

	body, err := readBoundedBody(resp.Body, 4<<20)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}
	if resp.StatusCode >= 400 {
		return UnifiedSnapshot{}, fmt.Errorf("KiwiVM API 返回异常状态 %d", resp.StatusCode)
	}

	var info struct {
		Error                 int      `json:"error"`
		Message               string   `json:"message"`
		Hostname              string   `json:"hostname"`
		NodeLocation          string   `json:"node_location"`
		NodeDatacenter        string   `json:"node_datacenter"`
		Plan                  string   `json:"plan"`
		PlanMonthlyData       int64    `json:"plan_monthly_data"`
		DataCounter           int64    `json:"data_counter"`
		MonthlyDataMultiplier int64    `json:"monthly_data_multiplier"`
		DataNextReset         int64    `json:"data_next_reset"`
		PlanDisk              int64    `json:"plan_disk"`
		PlanRAM               int64    `json:"plan_ram"`
		OS                    string   `json:"os"`
		Email                 string   `json:"email"`
		IPAddresses           []string `json:"ip_addresses"`
		IPNullroutes          any      `json:"ip_nullroutes"`
		Suspended             bool     `json:"suspended"`
		VeStatus              string   `json:"ve_status"`
		SSHPort               int64    `json:"ssh_port"`
	}
	if err := json.Unmarshal(body, &info); err != nil {
		return UnifiedSnapshot{}, fmt.Errorf("解析 KiwiVM 响应失败: %w", err)
	}
	if info.Error != 0 {
		if info.Error == 700005 || strings.Contains(strings.ToLower(info.Message), "auth") || strings.Contains(strings.ToLower(info.Message), "invalid") {
			return UnifiedSnapshot{}, ErrInvalidCredentials
		}
		return UnifiedSnapshot{}, fmt.Errorf("KiwiVM 返回错误 (%d): %s", info.Error, info.Message)
	}

	veid := clean.Get("veid")
	extID := "bwh:" + veid
	mult := info.MonthlyDataMultiplier
	if mult <= 0 {
		mult = 1
	}
	usedBytes := info.DataCounter * mult
	totalBytes := info.PlanMonthlyData * mult
	trafficGB := totalBytes / (1024 * 1024 * 1024)

	var resetDay int64 = 1
	var resetAtISO string
	if info.DataNextReset > 0 {
		rt := time.Unix(info.DataNextReset, 0).UTC()
		resetDay = int64(rt.Day())
		resetAtISO = rt.Format(time.RFC3339)
	}

	var v4, v6 string
	for _, rawIP := range info.IPAddresses {
		if addr, perr := netip.ParseAddr(strings.TrimSpace(rawIP)); perr == nil {
			if addr.Is4() && v4 == "" {
				v4 = addr.String()
			} else if addr.Is6() && v6 == "" {
				v6 = addr.String()
			}
		}
	}

	region := normalizeRegionCode(info.NodeLocation + " " + info.NodeDatacenter)
	host := strings.TrimSpace(info.Hostname)
	if host == "" {
		host = "BWH-" + veid
	}
	status := "active"
	if info.Suspended || strings.EqualFold(info.VeStatus, "Stopped") {
		status = "standby"
	}
	sshPort := info.SSHPort
	if sshPort <= 0 || sshPort > 65535 {
		sshPort = 22
	}

	nullrouted := info.Suspended
	switch nr := info.IPNullroutes.(type) {
	case []any:
		if len(nr) > 0 {
			nullrouted = true
		}
	case map[string]any:
		if len(nr) > 0 {
			nullrouted = true
		}
	}

	snap := UnifiedSnapshot{
		Provider: "bandwagon",
		Scopes:   []string{"getLiveServiceInfo"},
	}
	if info.Email != "" {
		snap.AccountNames = []string{info.Email}
	}

	snap.Servers = append(snap.Servers, SyncedServer{
		ExternalID:      extID,
		PresetKey:       "bandwagon",
		Name:            host,
		Hostname:        host,
		ProviderName:    "搬瓦工 BandwagonHost",
		Kind:            "vps",
		Status:          status,
		Region:          region,
		Datacenter:      info.NodeDatacenter,
		OS:              info.OS,
		Arch:            "amd64",
		MemoryMB:        info.PlanRAM / (1024 * 1024),
		DiskGB:          info.PlanDisk / (1024 * 1024 * 1024),
		DiskType:        "ssd",
		TrafficGB:       trafficGB,
		TrafficRule:     "both",
		TrafficResetDay: resetDay,
		IPv4:            v4,
		IPv6:            v6,
		SSHPort:         sshPort,
		ConsoleURL:      "https://kiwivm.64clouds.com/",
		Tags:            []string{"BandwagonHost", info.Plan},
		Meta: ServerProviderMeta{
			Provider:          "bandwagon",
			ExternalID:        veid,
			Plan:              info.Plan,
			TrafficUsedBytes:  usedBytes,
			TrafficTotalBytes: totalBytes,
			TrafficResetAt:    resetAtISO,
			Suspended:         info.Suspended,
		},
	})

	if v4 != "" {
		risk := "clean"
		note := ""
		if nullrouted {
			risk = "high_risk"
			note = "KiwiVM 报告该 IP 处于封禁/黑洞或停机状态"
		}
		snap.IPs = append(snap.IPs, SyncedIP{
			ExternalID:     "bwh-ip4:" + veid,
			PresetKey:      "bandwagon",
			Address:        v4,
			NetworkScope:   "overseas_exit",
			Category:       "cloud_vps",
			ProviderName:   "搬瓦工 BandwagonHost",
			Label:          host,
			Region:         region,
			City:           info.NodeLocation,
			ASNType:        "hosting",
			OriginType:     "native",
			Role:           "primary",
			Status:         "active",
			RiskLevel:      risk,
			PurityNote:     note,
			HostExternalID: extID,
			HostLabel:      host,
			ConsoleURL:     "https://kiwivm.64clouds.com/",
			Tags:           []string{"BandwagonHost"},
		})
	}

	return snap, nil
}

// ============================================================================
// 4. Vultr API v2 (Instances + Bandwidth + DNS + Account Credit)
// ============================================================================

type VultrAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *VultrAdapter) ProviderKey() string { return "vultr" }

func (a *VultrAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.vultr.com/v2"
}

func (a *VultrAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	key := creds.Get("apiKey")
	if key == "" {
		key = creds.Get("apiToken")
	}
	if len(key) < 12 || strings.ContainsAny(key, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiKey": key}, MaskSecret(key), nil
}

func (a *VultrAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	key := clean.Get("apiKey")

	snap := UnifiedSnapshot{Provider: "vultr"}
	anyPermitted := false

	var acctPayload struct {
		Account struct {
			Name           string   `json:"name"`
			Email          string   `json:"email"`
			Balance        float64  `json:"balance"`
			PendingCharges float64  `json:"pending_charges"`
			ACLs           []string `json:"acls"`
		} `json:"account"`
	}
	if code, _, aErr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/account", key, nil, &acctPayload); aErr == nil {
		anyPermitted = true
		snap.Scopes = append(snap.Scopes, "account:read")
		ident := firstNonEmpty(acctPayload.Account.Email, acctPayload.Account.Name)
		if ident != "" {
			snap.AccountNames = []string{ident}
		}
		// Vultr uses negative balance for prepaid credit (e.g. -50.00 = $50 credit).
		var remCredit float64
		creditKnown := acctPayload.Account.Balance < 0
		if creditKnown {
			remCredit = roundMoney(math.Max(0, (-acctPayload.Account.Balance)-acctPayload.Account.PendingCharges))
		}
		snap.Quota = &QuotaSnapshot{
			Balance:      remCredit,
			BalanceKnown: creditKnown,
			Unit:         "USD",
			UsedMonth:    roundMoney(math.Max(0, acctPayload.Account.PendingCharges)),
		}
		snap.AccountHint = &SyncedAccountHint{
			PresetKey:   "vultr",
			Platform:    "Vultr",
			Identifier:  ident,
			Category:    "dev_cloud",
			Ecosystem:   "overseas",
			Region:      "US",
			SecurityURL: "https://my.vultr.com/settings/#settingsapi",
		}
	} else if code == http.StatusUnauthorized {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}

	var instPayload struct {
		Instances []struct {
			ID               string   `json:"id"`
			OS               string   `json:"os"`
			RAM              int64    `json:"ram"`
			Disk             int64    `json:"disk"`
			MainIP           string   `json:"main_ip"`
			VcpuCount        int64    `json:"vcpu_count"`
			Region           string   `json:"region"`
			Plan             string   `json:"plan"`
			Status           string   `json:"status"`
			PowerStatus      string   `json:"power_status"`
			V6MainIP         string   `json:"v6_main_ip"`
			InternalIP       string   `json:"internal_ip"`
			Label            string   `json:"label"`
			Hostname         string   `json:"hostname"`
			AllowedBandwidth float64  `json:"allowed_bandwidth"`
			Tags             []string `json:"tags"`
		} `json:"instances"`
	}
	if code, _, iErr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/instances?per_page=100", key, nil, &instPayload); iErr == nil {
		anyPermitted = true
		snap.Scopes = append(snap.Scopes, "instances:read")
		monthPrefix := time.Now().UTC().Format("2006-01-")

		for idx, inst := range instPayload.Instances {
			extID := "vultr:" + inst.ID
			name := firstNonEmpty(inst.Label, inst.Hostname, "vultr-"+inst.Region)
			host := firstNonEmpty(inst.Hostname, name)
			region := normalizeRegionCode(inst.Region)
			status := "active"
			if strings.EqualFold(inst.PowerStatus, "stopped") || strings.EqualFold(inst.Status, "suspended") {
				status = "standby"
			}
			v4 := strings.TrimSpace(inst.MainIP)
			if v4 == "0.0.0.0" {
				v4 = ""
			}
			v6 := strings.TrimSpace(inst.V6MainIP)
			if pfx, perr := netip.ParsePrefix(v6); perr == nil {
				v6 = pfx.Addr().String()
			}

			trafficGB := int64(math.Round(inst.AllowedBandwidth))
			totalBytes := trafficGB * 1024 * 1024 * 1024
			var usedBytes int64
			if idx < 30 && inst.ID != "" {
				var bwPayload struct {
					Bandwidth map[string]struct {
						IncomingBytes int64 `json:"incoming_bytes"`
						OutgoingBytes int64 `json:"outgoing_bytes"`
					} `json:"bandwidth"`
				}
				if _, _, bwErr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/instances/"+url.PathEscape(inst.ID)+"/bandwidth", key, nil, &bwPayload); bwErr == nil {
					var sumIn, sumOut int64
					for day, entry := range bwPayload.Bandwidth {
						if strings.HasPrefix(day, monthPrefix) {
							sumIn += entry.IncomingBytes
							sumOut += entry.OutgoingBytes
						}
					}
					if sumIn > sumOut {
						usedBytes = sumIn
					} else {
						usedBytes = sumOut
					}
				}
			}

			snap.Servers = append(snap.Servers, SyncedServer{
				ExternalID:      extID,
				PresetKey:       "vultr",
				Name:            name,
				Hostname:        host,
				ProviderName:    "Vultr",
				Kind:            "vps",
				Status:          status,
				Region:          region,
				Datacenter:      inst.Region,
				OS:              inst.OS,
				Arch:            "amd64",
				CPUCores:        inst.VcpuCount,
				MemoryMB:        inst.RAM,
				DiskGB:          inst.Disk,
				DiskType:        "nvme",
				TrafficGB:       trafficGB,
				TrafficRule:     "out",
				TrafficResetDay: 1,
				IPv4:            v4,
				IPv6:            v6,
				PrivateIP:       strings.TrimSpace(inst.InternalIP),
				SSHPort:         22,
				ConsoleURL:      "https://my.vultr.com/subs/?id=" + url.QueryEscape(inst.ID),
				Tags:            append([]string{"Vultr"}, inst.Tags...),
				Meta: ServerProviderMeta{
					Provider:          "vultr",
					ExternalID:        inst.ID,
					Plan:              inst.Plan,
					TrafficUsedBytes:  usedBytes,
					TrafficTotalBytes: totalBytes,
					Suspended:         strings.EqualFold(inst.Status, "suspended"),
				},
			})

			if v4 != "" {
				snap.IPs = append(snap.IPs, SyncedIP{
					ExternalID:     "vultr-ip4:" + inst.ID,
					PresetKey:      "vultr",
					Address:        v4,
					NetworkScope:   "overseas_exit",
					Category:       "cloud_vps",
					ProviderName:   "Vultr",
					Label:          name,
					Region:         region,
					City:           strings.ToUpper(inst.Region),
					ASNType:        "hosting",
					OriginType:     "native",
					Role:           "primary",
					Status:         "active",
					RiskLevel:      "unassessed",
					HostExternalID: extID,
					HostLabel:      name,
					ConsoleURL:     "https://my.vultr.com/subs/?id=" + url.QueryEscape(inst.ID),
					Tags:           []string{"Vultr"},
				})
			}
		}
	} else if code == http.StatusUnauthorized {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}

	var domPayload struct {
		Domains []struct {
			Domain string `json:"domain"`
		} `json:"domains"`
	}
	if code, _, dErr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/domains?per_page=100", key, nil, &domPayload); dErr == nil {
		anyPermitted = true
		snap.Scopes = append(snap.Scopes, "dns:read")
		for idx, dom := range domPayload.Domains {
			zName := strings.ToLower(strings.TrimSpace(dom.Domain))
			if zName == "" {
				continue
			}
			var recs []SyncedDNSRecord
			if idx < 35 {
				var recPayload struct {
					Records []struct {
						ID   string `json:"id"`
						Type string `json:"type"`
						Name string `json:"name"`
						Data string `json:"data"`
						TTL  int    `json:"ttl"`
					} `json:"records"`
				}
				if _, _, rErr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/domains/"+url.PathEscape(zName)+"/records?per_page=100", key, nil, &recPayload); rErr == nil {
					for _, r := range recPayload.Records {
						if r.Type == "NS" || r.Type == "SOA" {
							continue
						}
						fqdn := zName
						if r.Name != "" && r.Name != "@" {
							fqdn = r.Name + "." + zName
						}
						recs = append(recs, SyncedDNSRecord{
							ID:      r.ID,
							Type:    r.Type,
							Name:    fqdn,
							Content: strings.Trim(r.Data, "."),
							TTL:     r.TTL,
						})
					}
				}
			}
			snap.Zones = append(snap.Zones, ZoneSnapshot{
				ZoneID:          "vultr:" + zName,
				Name:            zName,
				Status:          "active",
				DNSProviderName: "Vultr DNS",
				ConsoleURL:      "https://my.vultr.com/dns/",
				Records:         recs,
			})
		}
	} else if code == http.StatusUnauthorized {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}

	if !anyPermitted {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}
	return snap, nil
}

// ============================================================================
// 5. Linode / Akamai Cloud API v4 (Linodes + Transfer + DNS Domains)
// ============================================================================

type LinodeAdapter struct {
	BaseURL    string
	HTTPClient *http.Client
}

func (a *LinodeAdapter) ProviderKey() string { return "linode" }

func (a *LinodeAdapter) baseURL() string {
	if strings.TrimSpace(a.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	}
	return "https://api.linode.com/v4"
}

func (a *LinodeAdapter) ValidateCredentials(creds Credentials) (Credentials, string, error) {
	tok := creds.Get("apiToken")
	if len(tok) < 16 || strings.ContainsAny(tok, " \t\r\n") {
		return nil, "", ErrInvalidCredentials
	}
	return Credentials{"apiToken": tok}, MaskSecret(tok), nil
}

func (a *LinodeAdapter) Fetch(ctx context.Context, creds Credentials) (UnifiedSnapshot, error) {
	clean, _, err := a.ValidateCredentials(creds)
	if err != nil {
		return UnifiedSnapshot{}, err
	}
	tok := clean.Get("apiToken")

	snap := UnifiedSnapshot{Provider: "linode"}
	anyPermitted := false

	var profileResp struct {
		Username string `json:"username"`
		Email    string `json:"email"`
	}
	if code, _, pErr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/profile", tok, nil, &profileResp); pErr == nil {
		anyPermitted = true
		if ident := firstNonEmpty(profileResp.Username, profileResp.Email); ident != "" {
			snap.AccountNames = []string{ident}
		}
	} else if code == http.StatusUnauthorized {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}

	var linPayload struct {
		Data []struct {
			ID     int64    `json:"id"`
			Label  string   `json:"label"`
			Region string   `json:"region"`
			Image  string   `json:"image"`
			Type   string   `json:"type"`
			Status string   `json:"status"`
			IPv4   []string `json:"ipv4"`
			IPv6   string   `json:"ipv6"`
			Tags   []string `json:"tags"`
			Specs  struct {
				Disk     int64 `json:"disk"`
				Memory   int64 `json:"memory"`
				Vcpus    int64 `json:"vcpus"`
				Transfer int64 `json:"transfer"`
			} `json:"specs"`
		} `json:"data"`
	}
	if code, _, lErr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/linode/instances?page_size=100", tok, nil, &linPayload); lErr == nil {
		anyPermitted = true
		snap.Scopes = append(snap.Scopes, "linodes:read_only")

		for idx, inst := range linPayload.Data {
			extID := fmt.Sprintf("linode:%d", inst.ID)
			name := firstNonEmpty(inst.Label, fmt.Sprintf("linode-%d", inst.ID))
			region := normalizeRegionCode(inst.Region)
			status := "active"
			if inst.Status == "offline" || inst.Status == "shutting_down" || inst.Status == "stopped" {
				status = "standby"
			}

			var pubV4, privV4 string
			for _, rawIP := range inst.IPv4 {
				if addr, perr := netip.ParseAddr(strings.TrimSpace(rawIP)); perr == nil {
					if addr.IsPrivate() {
						if privV4 == "" {
							privV4 = addr.String()
						}
					} else if pubV4 == "" {
						pubV4 = addr.String()
					}
				}
			}
			v6 := strings.TrimSpace(inst.IPv6)
			if pfx, perr := netip.ParsePrefix(v6); perr == nil {
				v6 = pfx.Addr().String()
			}

			osLabel := strings.TrimPrefix(strings.TrimSpace(inst.Image), "linode/")
			diskGB := inst.Specs.Disk / 1024
			trafficGB := inst.Specs.Transfer
			totalBytes := trafficGB * 1024 * 1024 * 1024
			var usedBytes int64
			if idx < 30 {
				var tfResp struct {
					Used int64 `json:"used"`
				}
				if _, _, tErr := doBearerGetJSON(ctx, a.HTTPClient, fmt.Sprintf("%s/linode/instances/%d/transfer", a.baseURL(), inst.ID), tok, nil, &tfResp); tErr == nil {
					usedBytes = tfResp.Used
				}
			}

			consoleURL := fmt.Sprintf("https://cloud.linode.com/linodes/%d", inst.ID)
			snap.Servers = append(snap.Servers, SyncedServer{
				ExternalID:      extID,
				PresetKey:       "linode",
				Name:            name,
				Hostname:        name,
				ProviderName:    "Linode (Akamai)",
				Kind:            "vps",
				Status:          status,
				Region:          region,
				Datacenter:      inst.Region,
				OS:              osLabel,
				Arch:            "amd64",
				CPUCores:        inst.Specs.Vcpus,
				MemoryMB:        inst.Specs.Memory,
				DiskGB:          diskGB,
				DiskType:        "ssd",
				TrafficGB:       trafficGB,
				TrafficRule:     "out",
				TrafficResetDay: 1,
				IPv4:            pubV4,
				IPv6:            v6,
				PrivateIP:       privV4,
				SSHPort:         22,
				ConsoleURL:      consoleURL,
				Tags:            append([]string{"Linode"}, inst.Tags...),
				Meta: ServerProviderMeta{
					Provider:          "linode",
					ExternalID:        strconv.FormatInt(inst.ID, 10),
					Plan:              inst.Type,
					TrafficUsedBytes:  usedBytes,
					TrafficTotalBytes: totalBytes,
				},
			})

			if pubV4 != "" {
				snap.IPs = append(snap.IPs, SyncedIP{
					ExternalID:     fmt.Sprintf("linode-ip4:%d", inst.ID),
					PresetKey:      "linode",
					Address:        pubV4,
					NetworkScope:   "overseas_exit",
					Category:       "cloud_vps",
					ProviderName:   "Linode (Akamai)",
					Label:          name,
					Region:         region,
					City:           inst.Region,
					ASNType:        "hosting",
					OriginType:     "native",
					Role:           "primary",
					Status:         "active",
					RiskLevel:      "unassessed",
					HostExternalID: extID,
					HostLabel:      name,
					ConsoleURL:     consoleURL,
					Tags:           []string{"Linode"},
				})
			}
		}
	} else if code == http.StatusUnauthorized {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}

	var domPayload struct {
		Data []struct {
			ID     int64  `json:"id"`
			Domain string `json:"domain"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if code, _, dErr := doBearerGetJSON(ctx, a.HTTPClient, a.baseURL()+"/domains?page_size=100", tok, nil, &domPayload); dErr == nil {
		anyPermitted = true
		snap.Scopes = append(snap.Scopes, "domains:read_only")
		for idx, dom := range domPayload.Data {
			zName := strings.ToLower(strings.TrimSpace(dom.Domain))
			if zName == "" {
				continue
			}
			var recs []SyncedDNSRecord
			if idx < 35 {
				var recPayload struct {
					Data []struct {
						ID     int64  `json:"id"`
						Type   string `json:"type"`
						Name   string `json:"name"`
						Target string `json:"target"`
						TTLSec int    `json:"ttl_sec"`
					} `json:"data"`
				}
				if _, _, rErr := doBearerGetJSON(ctx, a.HTTPClient, fmt.Sprintf("%s/domains/%d/records?page_size=100", a.baseURL(), dom.ID), tok, nil, &recPayload); rErr == nil {
					for _, r := range recPayload.Data {
						if r.Type == "NS" || r.Type == "SOA" {
							continue
						}
						fqdn := zName
						if r.Name != "" && r.Name != "@" {
							fqdn = r.Name + "." + zName
						}
						recs = append(recs, SyncedDNSRecord{
							ID:      strconv.FormatInt(r.ID, 10),
							Type:    r.Type,
							Name:    fqdn,
							Content: strings.Trim(r.Target, "."),
							TTL:     r.TTLSec,
						})
					}
				}
			}
			snap.Zones = append(snap.Zones, ZoneSnapshot{
				ZoneID:          fmt.Sprintf("linode:%d", dom.ID),
				Name:            zName,
				Status:          firstNonEmpty(strings.ToLower(dom.Status), "active"),
				DNSProviderName: "Linode DNS",
				ConsoleURL:      fmt.Sprintf("https://cloud.linode.com/domains/%d", dom.ID),
				Records:         recs,
			})
		}
	} else if code == http.StatusUnauthorized {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}

	if !anyPermitted {
		return UnifiedSnapshot{}, ErrInvalidCredentials
	}
	return snap, nil
}
