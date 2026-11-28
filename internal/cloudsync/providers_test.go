package cloudsync_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Yueyanc/internet-resource-manager/internal/cloudsync"
)

func TestTailscaleOAuthAdapterFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/oauth/token":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if r.FormValue("client_id") != "kClient12345" || r.FormValue("client_secret") != "tskey-client-secret-abcdef" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "ts-access-tok-1"})
		case "/api/v2/tailnet/-/devices":
			if r.Header.Get("Authorization") != "Bearer ts-access-tok-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"devices": []map[string]any{
					{
						"nodeId":        "node-mac-1",
						"name":          "mac-mini.tail99.ts.net",
						"hostname":      "mac-mini",
						"os":            "macOS",
						"clientVersion": "1.76.1",
						"lastSeen":      "2026-11-15T12:00:00Z",
						"online":        true,
						"addresses":     []string{"100.88.1.12", "fd7a:115c:a1e0::12"},
						"tags":          []string{"tag:homelab"},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter := &cloudsync.TailscaleAdapter{BaseURL: srv.URL, HTTPClient: srv.Client()}
	creds, hint, err := adapter.ValidateCredentials(cloudsync.Credentials{
		"clientId":     "kClient12345",
		"clientSecret": "tskey-client-secret-abcdef",
	})
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if hint == "" {
		t.Fatal("expected masked hint")
	}

	snap, err := adapter.Fetch(t.Context(), creds)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(snap.Servers) != 1 || snap.Servers[0].PrivateIP != "100.88.1.12" || snap.Servers[0].Kind != "homelab" {
		t.Fatalf("unexpected servers: %+v", snap.Servers)
	}
	if len(snap.IPs) != 1 || snap.IPs[0].NetworkScope != "overlay_private" || snap.IPs[0].Address != "100.88.1.12" {
		t.Fatalf("unexpected ips: %+v", snap.IPs)
	}
	if len(snap.AccountNames) != 1 || snap.AccountNames[0] != "tail99.ts.net" {
		t.Fatalf("unexpected tailnet account names: %+v", snap.AccountNames)
	}
}

func TestBandwagonAndHetznerAdaptersFetch(t *testing.T) {
	bwhSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/getLiveServiceInfo" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("veid") != "1889900" || r.URL.Query().Get("api_key") != "private_bwh_secret_key" {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": 700005, "message": "Authentication failure"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error":                   0,
			"vm_type":                 "kvm",
			"hostname":                "gia-lax-01",
			"node_location":           "US, California",
			"node_datacenter":         "US: Los Angeles, California (DC6 CT CN2GIA-E)",
			"plan":                    "BIGGERBOX-PRO",
			"plan_monthly_data":       int64(1000) * 1024 * 1024 * 1024,
			"data_counter":            int64(250) * 1024 * 1024 * 1024,
			"monthly_data_multiplier": 1,
			"data_next_reset":         int64(1796083200),
			"plan_disk":               int64(40) * 1024 * 1024 * 1024,
			"plan_ram":                int64(2048) * 1024 * 1024,
			"os":                      "debian-12-x86_64",
			"ip_addresses":            []string{"45.78.10.22"},
			"ip_nullroutes":           map[string]any{},
			"ssh_port":                28122,
			"ve_status":               "Running",
		})
	}))
	defer bwhSrv.Close()

	bwh := &cloudsync.BandwagonAdapter{BaseURL: bwhSrv.URL, HTTPClient: bwhSrv.Client()}
	creds, _, err := bwh.ValidateCredentials(cloudsync.Credentials{"veid": "1889900", "apiKey": "private_bwh_secret_key"})
	if err != nil {
		t.Fatal(err)
	}
	bwhSnap, err := bwh.Fetch(t.Context(), creds)
	if err != nil {
		t.Fatalf("bwh fetch: %v", err)
	}
	if len(bwhSnap.Servers) != 1 || bwhSnap.Servers[0].SSHPort != 28122 || bwhSnap.Servers[0].Meta.TrafficUsedBytes == 0 {
		t.Fatalf("unexpected bwh server: %+v", bwhSnap.Servers)
	}
	if len(bwhSnap.IPs) != 1 || bwhSnap.IPs[0].Address != "45.78.10.22" {
		t.Fatalf("unexpected bwh ip: %+v", bwhSnap.IPs)
	}

	hzSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hz_readonly_token_123456" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/servers":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"servers": []map[string]any{
					{
						"id":               42,
						"name":             "de-edge-01",
						"status":           "running",
						"outgoing_traffic": int64(120) * 1000 * 1000 * 1000,
						"included_traffic": int64(20000) * 1000 * 1000 * 1000,
						"public_net": map[string]any{
							"ipv4": map[string]any{"ip": "95.216.10.20"},
							"ipv6": map[string]any{"ip": "2a01:4f9:c010::/64"},
						},
						"server_type": map[string]any{
							"name":         "cpx21",
							"cores":        3,
							"memory":       4.0,
							"disk":         80,
							"architecture": "x86",
						},
						"datacenter": map[string]any{
							"name":     "fsn1-dc14",
							"location": map[string]any{"country": "DE", "city": "Falkenstein"},
						},
						"image": map[string]any{"os_flavor": "ubuntu", "os_version": "24.04"},
					},
				},
				"meta": map[string]any{"pagination": map[string]any{"next_page": nil}},
			})
		case "/primary_ips":
			_ = json.NewEncoder(w).Encode(map[string]any{"primary_ips": []any{}})
		case "/floating_ips":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"floating_ips": []map[string]any{
					{
						"id":            77,
						"name":          "de-float-01",
						"ip":            "95.216.99.99",
						"type":          "ipv4",
						"server":        42,
						"home_location": map[string]any{"country": "DE", "city": "Falkenstein"},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer hzSrv.Close()

	hz := &cloudsync.HetznerAdapter{BaseURL: hzSrv.URL, HTTPClient: hzSrv.Client()}
	hzCreds, _, err := hz.ValidateCredentials(cloudsync.Credentials{"apiToken": "hz_readonly_token_123456"})
	if err != nil {
		t.Fatal(err)
	}
	hzSnap, err := hz.Fetch(t.Context(), hzCreds)
	if err != nil {
		t.Fatalf("hz fetch: %v", err)
	}
	if len(hzSnap.Servers) != 1 || hzSnap.Servers[0].Region != "DE" || hzSnap.Servers[0].CPUCores != 3 {
		t.Fatalf("unexpected hetzner server: %+v", hzSnap.Servers)
	}
	if len(hzSnap.IPs) != 2 {
		t.Fatalf("expected primary ipv4 + floating ipv4, got %+v", hzSnap.IPs)
	}
}

func TestPorkbunAliyunAndTencentAdaptersFetch(t *testing.T) {
	pbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/ping":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "SUCCESS", "yourIp": "1.2.3.4"})
		case r.URL.Path == "/domain/listAll":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "SUCCESS",
				"domains": []map[string]any{
					{
						"domain":       "indie.dev",
						"status":       "ACTIVE",
						"expireDate":   "2028-09-10 12:00:00",
						"autoRenew":    1,
						"whoisPrivacy": 1,
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/domain/getNs/"):
			// External Cloudflare NS -> RegistrarOnly should be true!
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "SUCCESS",
				"ns":     []string{"ada.ns.cloudflare.com", "bob.ns.cloudflare.com"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer pbSrv.Close()

	pb := &cloudsync.PorkbunAdapter{BaseURL: pbSrv.URL, HTTPClient: pbSrv.Client()}
	pbCreds, _, err := pb.ValidateCredentials(cloudsync.Credentials{"apiKey": "pk1_key_12345", "secretApiKey": "sk1_sec_67890"})
	if err != nil {
		t.Fatal(err)
	}
	pbSnap, err := pb.Fetch(t.Context(), pbCreds)
	if err != nil {
		t.Fatalf("porkbun fetch: %v", err)
	}
	if len(pbSnap.Zones) != 1 || !pbSnap.Zones[0].RegistrarOnly || pbSnap.Registrar["indie.dev"].ExpiresAt != "2028-09-10" {
		t.Fatalf("expected Porkbun domain without Porkbun DNS records to be RegistrarOnly: %+v / %+v", pbSnap.Zones, pbSnap.Registrar)
	}

	aliSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.URL.Query().Get("Action")
		if r.URL.Query().Get("Signature") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch action {
		case "QueryDomainList":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"TotalItemNum": 1,
				"TotalPageNum": 1,
				"Data": map[string]any{
					"Domain": []map[string]any{
						{
							"DomainName":     "aliyun-demo.cn",
							"ExpirationDate": "2027-12-31 00:00:00",
							"DomainStatus":   "3",
						},
					},
				},
			})
		case "DescribeDomains":
			_ = json.NewEncoder(w).Encode(map[string]any{"TotalCount": 0, "Domains": map[string]any{"Domain": []any{}}})
		case "ListRegions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Regions": []map[string]any{{"RegionId": "cn-hongkong"}},
			})
		case "ListInstances":
			region := r.URL.Query().Get("RegionId")
			if region == "cn-hongkong" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"TotalCount": 1,
					"Instances": []map[string]any{
						{
							"InstanceId":      "swas-hk-1",
							"InstanceName":    "hk-light-01",
							"PublicIpAddress": "47.242.10.88",
							"InnerIpAddress":  "172.16.0.5",
							"Status":          "Running",
							"ExpiredTime":     "2027-06-01T16:00:00Z",
							"RegionId":        "cn-hongkong",
							"ResourceSpec": map[string]any{
								"Cpu":       2,
								"Memory":    2.0,
								"DiskSize":  60,
								"Bandwidth": 30,
								"Flow":      1024.0,
							},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"TotalCount": 0, "Instances": []any{}})
		case "ListPlans":
			_ = json.NewEncoder(w).Encode(map[string]any{"Plans": []any{}})
		case "DescribeInstances":
			_ = json.NewEncoder(w).Encode(map[string]any{"TotalCount": 0, "Instances": map[string]any{"Instance": []any{}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer aliSrv.Close()

	ali := &cloudsync.AliyunAdapter{EndpointOverride: aliSrv.URL, HTTPClient: aliSrv.Client()}
	aliCreds, _, err := ali.ValidateCredentials(cloudsync.Credentials{"accessKeyId": "LTAI5tDemoKey12345", "accessKeySecret": "DemoSecretKey1234567890"})
	if err != nil {
		t.Fatal(err)
	}
	aliSnap, err := ali.Fetch(t.Context(), aliCreds)
	if err != nil {
		t.Fatalf("aliyun fetch: %v", err)
	}
	if len(aliSnap.Zones) != 1 || aliSnap.Zones[0].Name != "aliyun-demo.cn" {
		t.Fatalf("unexpected aliyun zones: %+v", aliSnap.Zones)
	}
	if len(aliSnap.Servers) != 1 || aliSnap.Servers[0].Region != "HK" || aliSnap.Servers[0].IPv4 != "47.242.10.88" {
		t.Fatalf("unexpected aliyun servers: %+v", aliSnap.Servers)
	}

	tcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Header.Get("X-TC-Action") {
		case "DescribeDomainNameList":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{
					"TotalCount": 1,
					"DomainSet": []map[string]any{
						{
							"DomainName":     "qcloud-demo.com",
							"ExpirationDate": "2028-05-20",
							"AutoRenew":      1,
						},
					},
				},
			})
		case "DescribeDomainList":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{
					"DomainList": []map[string]any{
						{
							"DomainId":     99,
							"Name":         "qcloud-demo.com",
							"Status":       "ENABLE",
							"EffectiveDNS": []string{"f1g1ns1.dnspod.net", "f1g1ns2.dnspod.net"},
						},
					},
				},
			})
		case "DescribeRecordList":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{
					"RecordList": []map[string]any{
						{
							"RecordId": 1001,
							"Name":     "@",
							"Type":     "A",
							"Value":    "43.132.10.20",
							"TTL":      600,
							"Status":   "ENABLE",
						},
					},
				},
			})
		case "DescribeRegions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{
					"RegionSet": []map[string]any{{"Region": "ap-singapore"}},
				},
			})
		case "DescribeInstances":
			if r.Header.Get("X-TC-Region") == "ap-singapore" && r.Header.Get("X-TC-Version") == "2020-03-24" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"Response": map[string]any{
						"TotalCount": 1,
						"InstanceSet": []map[string]any{
							{
								"InstanceId":         "lhins-sg-01",
								"InstanceName":       "sg-lighthouse-01",
								"CPU":                2,
								"Memory":             4,
								"SystemDisk":         map[string]any{"DiskSize": 80, "DiskType": "CLOUD_SSD"},
								"InternetAccessible": map[string]any{"InternetMaxBandwidthOut": 30},
								"PublicAddresses":    []string{"43.132.10.20"},
								"PrivateAddresses":   []string{"10.0.4.8"},
								"OsName":             "Ubuntu 24.04 LTS",
								"InstanceState":      "RUNNING",
								"ExpiredTime":        "2027-10-01T00:00:00Z",
							},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Response": map[string]any{"TotalCount": 0, "InstanceSet": []any{}}})
		case "DescribeInstancesTrafficPackages":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{
					"InstanceTrafficPackageSet": []map[string]any{
						{
							"InstanceId": "lhins-sg-01",
							"TrafficPackageSet": []map[string]any{
								{
									"TrafficUsed":         int64(180) * 1024 * 1024 * 1024,
									"TrafficPackageTotal": int64(2048) * 1024 * 1024 * 1024,
								},
							},
						},
					},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"Response": map[string]any{}})
		}
	}))
	defer tcSrv.Close()

	tc := &cloudsync.TencentAdapter{EndpointOverride: tcSrv.URL, HTTPClient: tcSrv.Client()}
	tcCreds, _, err := tc.ValidateCredentials(cloudsync.Credentials{"secretId": "AKIDDemoTencent12345", "secretKey": "SecretDemoTencent12345678"})
	if err != nil {
		t.Fatal(err)
	}
	tcSnap, err := tc.Fetch(t.Context(), tcCreds)
	if err != nil {
		t.Fatalf("tencent fetch: %v", err)
	}
	if len(tcSnap.Zones) != 1 || len(tcSnap.Zones[0].Records) != 1 || tcSnap.Registrar["qcloud-demo.com"].ExpiresAt != "2028-05-20" {
		t.Fatalf("unexpected tencent zones/registrar: %+v / %+v", tcSnap.Zones, tcSnap.Registrar)
	}
	if len(tcSnap.Servers) != 1 || tcSnap.Servers[0].Region != "SG" || tcSnap.Servers[0].Meta.TrafficTotalBytes == 0 {
		t.Fatalf("unexpected tencent servers: %+v", tcSnap.Servers)
	}
}

func TestVultrLinodeAndZeroTierAdaptersFetch(t *testing.T) {
	vultrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer vultr_pat_key_123456" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/account":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": map[string]any{
					"name":            "Vultr User",
					"email":           "ops@vultr-demo.io",
					"balance":         -40.0,
					"pending_charges": 5.5,
				},
			})
		case "/instances":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"instances": []map[string]any{
					{
						"id":                "inst-tyo-01",
						"label":             "tyo-vc2-01",
						"hostname":          "tyo-vc2-01",
						"os":                "Ubuntu 24.04 LTS x64",
						"ram":               2048,
						"disk":              55,
						"vcpu_count":        1,
						"region":            "nrt",
						"plan":              "vc2-1c-2gb",
						"status":            "active",
						"power_status":      "running",
						"main_ip":           "149.28.20.30",
						"internal_ip":       "10.1.96.5",
						"allowed_bandwidth": 2000,
					},
				},
			})
		case "/instances/inst-tyo-01/bandwidth":
			_ = json.NewEncoder(w).Encode(map[string]any{"bandwidth": map[string]any{}})
		case "/domains":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"domains": []map[string]any{{"domain": "vultr-edge.io"}},
			})
		case "/domains/vultr-edge.io/records":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"records": []map[string]any{
					{"id": "rec-1", "type": "A", "name": "api", "data": "149.28.20.30", "ttl": 300},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer vultrSrv.Close()

	vultr := &cloudsync.VultrAdapter{BaseURL: vultrSrv.URL, HTTPClient: vultrSrv.Client()}
	vSnap, err := vultr.Fetch(t.Context(), cloudsync.Credentials{"apiKey": "vultr_pat_key_123456"})
	if err != nil {
		t.Fatalf("vultr fetch: %v", err)
	}
	if len(vSnap.Servers) != 1 || vSnap.Servers[0].Region != "JP" || vSnap.Servers[0].PresetKey != "vultr" {
		t.Fatalf("unexpected vultr servers: %+v", vSnap.Servers)
	}
	if vSnap.Quota == nil || !vSnap.Quota.BalanceKnown || vSnap.Quota.Balance != 34.5 {
		t.Fatalf("expected Vultr net credit 34.5 USD, got %+v", vSnap.Quota)
	}
	if len(vSnap.Zones) != 1 || len(vSnap.Zones[0].Records) != 1 {
		t.Fatalf("unexpected vultr zones: %+v", vSnap.Zones)
	}

	linSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer linode_ro_token_12345678" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/profile":
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "akamai-ops"})
		case "/linode/instances":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"id":     501,
						"label":  "sg-nanode-1",
						"region": "ap-south",
						"image":  "linode/debian12",
						"type":   "g6-nanode-1",
						"status": "running",
						"ipv4":   []string{"172.104.55.66", "192.168.150.10"},
						"ipv6":   "2400:8902::1/128",
						"specs":  map[string]any{"disk": 25600, "memory": 1024, "vcpus": 1, "transfer": 1000},
					},
				},
			})
		case "/linode/instances/501/transfer":
			_ = json.NewEncoder(w).Encode(map[string]any{"used": int64(50) * 1024 * 1024 * 1024})
		case "/domains":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer linSrv.Close()

	lin := &cloudsync.LinodeAdapter{BaseURL: linSrv.URL, HTTPClient: linSrv.Client()}
	lSnap, err := lin.Fetch(t.Context(), cloudsync.Credentials{"apiToken": "linode_ro_token_12345678"})
	if err != nil {
		t.Fatalf("linode fetch: %v", err)
	}
	if len(lSnap.Servers) != 1 || lSnap.Servers[0].Region != "SG" || lSnap.Servers[0].DiskGB != 25 || lSnap.Servers[0].PrivateIP != "192.168.150.10" {
		t.Fatalf("unexpected linode server: %+v", lSnap.Servers)
	}

	ztSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token zt_central_token_abcdef123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/network":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "8056c2e21c000001", "config": map[string]any{"name": "homelab-lan"}},
			})
		case "/network/8056c2e21c000001/member":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"nodeId":        "ab12cd34ef",
					"name":          "pve-router",
					"lastSeen":      int64(1760000000000),
					"clientVersion": "1.14.2",
					"config": map[string]any{
						"authorized":    true,
						"ipAssignments": []string{"10.147.20.8"},
					},
				},
				{
					"nodeId": "unauth9999",
					"name":   "rogue",
					"config": map[string]any{"authorized": false, "ipAssignments": []string{"10.147.20.99"}},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ztSrv.Close()

	zt := &cloudsync.ZeroTierAdapter{BaseURL: ztSrv.URL, HTTPClient: ztSrv.Client()}
	ztSnap, err := zt.Fetch(t.Context(), cloudsync.Credentials{"apiToken": "zt_central_token_abcdef123"})
	if err != nil {
		t.Fatalf("zerotier fetch: %v", err)
	}
	if len(ztSnap.Servers) != 1 || len(ztSnap.IPs) != 1 || ztSnap.IPs[0].Address != "10.147.20.8" || ztSnap.IPs[0].PresetKey != "zerotier" {
		t.Fatalf("unexpected zerotier snapshot: servers=%+v ips=%+v", ztSnap.Servers, ztSnap.IPs)
	}
}

func TestDynadotAndNameSiloAdaptersFetch(t *testing.T) {
	dynaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "dynadot_api3_secret" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Response": map[string]any{"ResponseCode": -1, "Error": "Invalid API key"},
			})
			return
		}
		switch r.URL.Query().Get("command") {
		case "list_domain":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ListDomainInfoResponse": map[string]any{
					"ResponseCode": 0,
					"Status":       "success",
					"MainDomains": []map[string]any{
						{
							"Name":        "dynadot-asset.org",
							"Expiration":  "1830297600000", // 2028-01-01 UTC
							"Locked":      "yes",
							"Privacy":     "full",
							"RenewOption": "auto-renew",
							"NameServerSettings": map[string]any{
								"Type":        "Name Servers",
								"NameServers": []map[string]any{{"ServerName": "ns1.cloudflare.com"}},
							},
						},
					},
				},
			})
		case "account_info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"AccountInfoResponse": map[string]any{
					"AccountInfo": map[string]any{"Username": "dynauser", "AccountBalance": "$18.50"},
				},
			})
		}
	}))
	defer dynaSrv.Close()

	dyna := &cloudsync.DynadotAdapter{BaseURL: dynaSrv.URL, HTTPClient: dynaSrv.Client()}
	dSnap, err := dyna.Fetch(t.Context(), cloudsync.Credentials{"apiKey": "dynadot_api3_secret"})
	if err != nil {
		t.Fatalf("dynadot fetch: %v", err)
	}
	if len(dSnap.Zones) != 1 || !dSnap.Zones[0].RegistrarOnly || dSnap.Registrar["dynadot-asset.org"].ExpiresAt != "2028-01-01" {
		t.Fatalf("unexpected dynadot zones/registrar: %+v / %+v", dSnap.Zones, dSnap.Registrar)
	}
	if dSnap.Quota == nil || dSnap.Quota.Balance != 18.5 {
		t.Fatalf("unexpected dynadot balance: %+v", dSnap.Quota)
	}

	nsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "namesilo_secret_key" {
			_ = json.NewEncoder(w).Encode(map[string]any{"reply": map[string]any{"code": 110, "detail": "Invalid API Key"}})
			return
		}
		switch r.URL.Path {
		case "/listDomains":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"reply": map[string]any{
					"code":    300,
					"domains": map[string]any{"domain": []string{"silo-demo.net"}},
				},
			})
		case "/getAccountBalance":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"reply": map[string]any{"code": "300", "balance": "42.75"},
			})
		case "/getDomainInfo":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"reply": map[string]any{
					"code":        300,
					"expires":     "2029-03-15",
					"private":     "Yes",
					"auto_renew":  "No",
					"locked":      "Yes",
					"nameservers": map[string]any{"nameserver": []string{"ns1.dnsowl.com", "ns2.dnsowl.com"}},
				},
			})
		case "/dnsListRecords":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"reply": map[string]any{
					"code": 300,
					"resource_record": map[string]any{
						"record_id": "rr-1",
						"type":      "A",
						"host":      "silo-demo.net",
						"value":     "198.51.100.7",
						"ttl":       3600,
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer nsSrv.Close()

	ns := &cloudsync.NameSiloAdapter{BaseURL: nsSrv.URL, HTTPClient: nsSrv.Client()}
	nsSnap, err := ns.Fetch(t.Context(), cloudsync.Credentials{"apiKey": "namesilo_secret_key"})
	if err != nil {
		t.Fatalf("namesilo fetch: %v", err)
	}
	if len(nsSnap.Zones) != 1 || len(nsSnap.Zones[0].Records) != 1 || nsSnap.Registrar["silo-demo.net"].ExpiresAt != "2029-03-15" {
		t.Fatalf("unexpected namesilo snapshot: %+v / %+v", nsSnap.Zones, nsSnap.Registrar)
	}
	if nsSnap.Quota == nil || nsSnap.Quota.Balance != 42.75 {
		t.Fatalf("unexpected namesilo quota: %+v", nsSnap.Quota)
	}
}

func TestQuotaAndAccountPostureAdaptersFetch(t *testing.T) {
	mux := http.NewServeMux()

	// TikHub
	mux.HandleFunc("/api/v1/tikhub/user/get_user_info", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200,
			"api_key_data": map[string]any{
				"api_key_name": "prod-scraper",
				"expires_at":   "2027-08-01T00:00:00Z",
			},
			"user_data": map[string]any{
				"email":            "dev@tikhub.example",
				"balance":          19.85,
				"free_credit":      1.5,
				"account_disabled": false,
			},
		})
	})
	mux.HandleFunc("/api/v1/tikhub/user/get_user_daily_usage", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"today_cost": 0.35}})
	})

	// OpenRouter (simulate standard key where /credits returns 403 and /key returns 200)
	mux.HandleFunc("/openrouter/credits", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer sk-or-v1-mgmt-key-123" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"total_credits": 100.0, "total_usage": 37.5},
			})
			return
		}
		w.WriteHeader(http.StatusForbidden)
	})
	mux.HandleFunc("/openrouter/key", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"label":           "cursor-subkey",
				"usage_daily":     1.25,
				"usage_monthly":   14.8,
				"limit":           50.0,
				"limit_remaining": 35.2,
			},
		})
	})

	// DeepSeek
	mux.HandleFunc("/user/balance", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"is_available": true,
			"balance_infos": []map[string]any{
				{"currency": "CNY", "total_balance": "86.40", "granted_balance": "10.00", "topped_up_balance": "76.40"},
			},
		})
	})

	// 302.AI
	mux.HandleFunc("/dashboard/balance", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"balance": "28.90"},
		})
	})

	// New API (/api/user/self -> 500,000 units = $1 USD)
	mux.HandleFunc("/newapi/api/user/self", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("New-Api-User") != "1024" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"id":         1024,
				"username":   "relay_admin",
				"status":     1,
				"quota":      int64(7500000), // $15.00
				"used_quota": int64(2500000), // $5.00
			},
		})
	})

	// Apify
	mux.HandleFunc("/apify/users/me", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"username": "crawler_pro", "email": "crawl@apify.example"}})
	})
	mux.HandleFunc("/apify/users/me/limits", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"limits":  map[string]any{"maxMonthlyUsageUsd": 49.0},
				"current": map[string]any{"monthlyUsageUsd": 12.5},
			},
		})
	})

	// Firecrawl
	mux.HandleFunc("/v2/team/credit-usage", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    map[string]any{"remaining_credits": 2400, "plan_credits": 3000},
		})
	})

	// GitHub
	mux.HandleFunc("/github/user", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-OAuth-Scopes", "read:user")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"login":                     "octo-indie",
			"email":                     "octo@github.example",
			"two_factor_authentication": true,
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	th := &cloudsync.TikHubAdapter{BaseURL: srv.URL, HTTPClient: srv.Client()}
	thSnap, err := th.Fetch(t.Context(), cloudsync.Credentials{"apiKey": "tikhub_token_12345"})
	if err != nil || thSnap.Quota == nil || thSnap.Quota.Balance != 19.85 || thSnap.Quota.UsedToday != 0.35 {
		t.Fatalf("tikhub unexpected: err=%v quota=%+v", err, thSnap.Quota)
	}

	orStd := &cloudsync.OpenRouterAdapter{BaseURL: srv.URL + "/openrouter", HTTPClient: srv.Client()}
	orSnap, err := orStd.Fetch(t.Context(), cloudsync.Credentials{"apiKey": "sk-or-v1-standard-key-123"})
	if err != nil || orSnap.Quota == nil || !orSnap.Quota.BalanceKnown || orSnap.Quota.Balance != 35.2 {
		t.Fatalf("openrouter standard key fallback failed: err=%v quota=%+v", err, orSnap.Quota)
	}

	orMgmtSnap, err := orStd.Fetch(t.Context(), cloudsync.Credentials{"apiKey": "sk-or-v1-mgmt-key-123"})
	if err != nil || orMgmtSnap.Quota == nil || orMgmtSnap.Quota.Balance != 62.5 {
		t.Fatalf("openrouter management key failed: err=%v quota=%+v", err, orMgmtSnap.Quota)
	}

	ds := &cloudsync.DeepSeekAdapter{BaseURL: srv.URL, HTTPClient: srv.Client()}
	dsSnap, err := ds.Fetch(t.Context(), cloudsync.Credentials{"apiKey": "sk-deepseek-key-12345"})
	if err != nil || dsSnap.Quota == nil || dsSnap.Quota.Unit != "CNY" || dsSnap.Quota.Balance != 86.4 {
		t.Fatalf("deepseek failed: err=%v quota=%+v", err, dsSnap.Quota)
	}

	ai302 := &cloudsync.AI302Adapter{BaseURL: srv.URL, HTTPClient: srv.Client()}
	aiSnap, err := ai302.Fetch(t.Context(), cloudsync.Credentials{"apiKey": "sk-302ai-key-12345"})
	if err != nil || aiSnap.Quota == nil || aiSnap.Quota.Balance != 28.9 {
		t.Fatalf("302.ai failed: err=%v quota=%+v", err, aiSnap.Quota)
	}

	newAPI := &cloudsync.NewAPIAdapter{HTTPClient: srv.Client()}
	naSnap, err := newAPI.Fetch(t.Context(), cloudsync.Credentials{
		"baseUrl":     srv.URL + "/newapi/v1",
		"accessToken": "sys_token_abcdef12345",
		"userId":      "1024",
	})
	if err != nil || naSnap.Quota == nil || naSnap.Quota.Balance != 15.0 || naSnap.Quota.UsedMonth != 5.0 {
		t.Fatalf("new_api failed: err=%v quota=%+v", err, naSnap.Quota)
	}

	apify := &cloudsync.ApifyAdapter{BaseURL: srv.URL + "/apify", HTTPClient: srv.Client()}
	apSnap, err := apify.Fetch(t.Context(), cloudsync.Credentials{"apiToken": "apify_api_token_12345"})
	if err != nil || apSnap.Quota == nil || apSnap.Quota.Balance != 36.5 {
		t.Fatalf("apify failed: err=%v quota=%+v", err, apSnap.Quota)
	}

	fc := &cloudsync.FirecrawlAdapter{BaseURL: srv.URL, HTTPClient: srv.Client()}
	fcSnap, err := fc.Fetch(t.Context(), cloudsync.Credentials{"apiKey": "fc-secret-key-12345"})
	if err != nil || fcSnap.Quota == nil || fcSnap.Quota.Unit != "credits" || fcSnap.Quota.Balance != 2400 {
		t.Fatalf("firecrawl failed: err=%v quota=%+v", err, fcSnap.Quota)
	}

	gh := &cloudsync.GitHubAdapter{BaseURL: srv.URL + "/github", HTTPClient: srv.Client()}
	ghSnap, err := gh.Fetch(t.Context(), cloudsync.Credentials{"apiToken": "ghp_readonly_user_token123"})
	if err != nil || ghSnap.Quota == nil || ghSnap.Quota.TwoFactorEnabled == nil || !*ghSnap.Quota.TwoFactorEnabled {
		t.Fatalf("github posture check failed: err=%v quota=%+v", err, ghSnap.Quota)
	}
}

func TestRegistryCatalogAlignment(t *testing.T) {
	reg := cloudsync.NewDefaultRegistry(nil)
	specs := reg.Specs()
	if len(specs) < 23 {
		t.Fatalf("expected at least 23 provider specs in catalog, got %d", len(specs))
	}
	for _, sp := range specs {
		if _, _, err := reg.Adapter(sp.Key); err != nil {
			t.Fatalf("catalog provider %q missing registered adapter: %v", sp.Key, err)
		}
	}
}
