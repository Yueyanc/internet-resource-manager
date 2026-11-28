package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Yueyanc/internet-resource-manager/internal/server"
	"github.com/Yueyanc/internet-resource-manager/internal/storage"
)

func TestAccountShareLifecycleAndAccessControls(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shares.db")
	store, err := storage.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	handler := server.NewHandler(store, nil)

	var cookie *http.Cookie
	call := func(method, target string, body any, authenticated bool) *httptest.ResponseRecorder {
		var reader *strings.Reader
		if body != nil {
			data, _ := json.Marshal(body)
			reader = strings.NewReader(string(data))
		} else {
			reader = strings.NewReader("")
		}
		r := httptest.NewRequest(method, "http://127.0.0.1/api/v1"+target, reader)
		r.Header.Set("Content-Type", "application/json")
		if authenticated && cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	setup := call("POST", "/auth/setup", map[string]string{"username": "admin", "password": "test-only-password"}, false)
	if setup.Code != http.StatusCreated {
		t.Fatal(setup.Body.String())
	}
	cookie = setup.Result().Cookies()[0]

	// Create an account
	accResp := call("POST", "/accounts", map[string]any{
		"presetKey": "github", "platform": "GitHub", "label": "Work", "identifier": "dev@example.invalid",
		"uid": "", "category": "dev_cloud", "ecosystem": "overseas", "region": "GLOBAL",
		"role": "primary", "status": "active", "authMethod": "password",
		"recoveryAccountId": "", "recoveryEmail": "", "ssoAccountId": "", "phoneHint": "",
		"twoFactor": "totp", "recoveryCodes": "saved", "kycStatus": "none", "kycNote": "",
		"keepaliveCycle": "none", "keepaliveDays": 0, "nextCheckinDate": "", "lastCheckedAt": "",
		"vaultReference": "", "securityUrl": "", "notes": "", "archived": false,
	}, true)
	if accResp.Code != http.StatusCreated {
		t.Fatalf("create account failed: %d %s", accResp.Code, accResp.Body.String())
	}
	var acc struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(accResp.Body.Bytes(), &acc)

	// Unauthenticated share creation must fail with 401
	if unauth := call("POST", "/accounts/"+acc.ID+"/shares", map[string]any{
		"ciphertext": b64Bytes(0x42, 96), "expiresInSeconds": 3600,
	}, false); unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated share creation, got %d", unauth.Code)
	}

	// Create a passcode-protected burn-after-read share (maxViews = 1)
	cipher := b64Bytes(0x7a, 128)
	createResp := call("POST", "/accounts/"+acc.ID+"/shares", map[string]any{
		"label":            "For teammate",
		"ciphertext":       cipher,
		"expiresInSeconds": 3600,
		"maxViews":         1,
		"passcode":         "9527",
		"hasPassword":      true,
		"hasTotp":          true,
		"hasRecoveryCodes": false,
	}, true)
	if createResp.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating share, got %d: %s", createResp.Code, createResp.Body.String())
	}
	var created struct {
		Share struct {
			ID               string `json:"id"`
			Status           string `json:"status"`
			RequiresPasscode bool   `json:"requiresPasscode"`
			HasPassword      bool   `json:"hasPassword"`
			HasTotp          bool   `json:"hasTotp"`
			MaxViews         int64  `json:"maxViews"`
			ViewCount        int64  `json:"viewCount"`
		} `json:"share"`
		ShareToken string `json:"shareToken"`
	}
	if err := json.Unmarshal(createResp.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ShareToken == "" || !created.Share.RequiresPasscode || created.Share.Status != "active" {
		t.Fatalf("unexpected share create payload: %+v", created)
	}

	// Public GET metadata must NOT require auth, must NOT leak ciphertext, and must NOT increment viewCount
	metaResp := call("GET", "/shares/"+created.ShareToken, nil, false)
	if metaResp.Code != http.StatusOK {
		t.Fatalf("expected 200 on public meta, got %d: %s", metaResp.Code, metaResp.Body.String())
	}
	if strings.Contains(metaResp.Body.String(), cipher) {
		t.Fatal("public metadata response leaked ciphertext")
	}
	if metaResp.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("expected Referrer-Policy: no-referrer, got %q", metaResp.Header().Get("Referrer-Policy"))
	}

	// Wrong passcode must return 403 and NOT consume viewCount
	wrongPass := call("POST", "/shares/"+created.ShareToken+"/reveal", map[string]string{"passcode": "0000"}, false)
	if wrongPass.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong passcode, got %d: %s", wrongPass.Code, wrongPass.Body.String())
	}

	// Correct passcode reveals ciphertext and increments viewCount to 1
	revealResp := call("POST", "/shares/"+created.ShareToken+"/reveal", map[string]string{"passcode": "9527"}, false)
	if revealResp.Code != http.StatusOK {
		t.Fatalf("expected 200 revealing share, got %d: %s", revealResp.Code, revealResp.Body.String())
	}
	var revealed struct {
		Ciphertext string `json:"ciphertext"`
		ViewCount  int64  `json:"viewCount"`
	}
	_ = json.Unmarshal(revealResp.Body.Bytes(), &revealed)
	if revealed.Ciphertext != cipher || revealed.ViewCount != 1 {
		t.Fatalf("unexpected reveal payload: %+v", revealed)
	}

	// Second reveal must fail with 410 share_exhausted
	secondReveal := call("POST", "/shares/"+created.ShareToken+"/reveal", map[string]string{"passcode": "9527"}, false)
	if secondReveal.Code != http.StatusGone || !strings.Contains(secondReveal.Body.String(), "share_exhausted") {
		t.Fatalf("expected 410 share_exhausted, got %d: %s", secondReveal.Code, secondReveal.Body.String())
	}

	// Create a second unlimited share without passcode, then revoke it
	create2 := call("POST", "/accounts/"+acc.ID+"/shares", map[string]any{
		"label":            "Temp access",
		"ciphertext":       cipher,
		"expiresInSeconds": 7200,
		"maxViews":         0,
		"hasPassword":      true,
		"hasTotp":          true,
	}, true)
	if create2.Code != http.StatusCreated {
		t.Fatalf("expected 201 on second share, got %d: %s", create2.Code, create2.Body.String())
	}
	var created2 struct {
		Share struct {
			ID string `json:"id"`
		} `json:"share"`
		ShareToken string `json:"shareToken"`
	}
	_ = json.Unmarshal(create2.Body.Bytes(), &created2)

	// Revoke it
	revokeResp := call("POST", "/shares/"+created2.Share.ID+"/revoke", nil, true)
	if revokeResp.Code != http.StatusOK {
		t.Fatalf("expected 200 revoking share, got %d: %s", revokeResp.Code, revokeResp.Body.String())
	}

	// Revoked share must return 410 share_revoked
	revokedReveal := call("POST", "/shares/"+created2.ShareToken+"/reveal", nil, false)
	if revokedReveal.Code != http.StatusGone || !strings.Contains(revokedReveal.Body.String(), "share_revoked") {
		t.Fatalf("expected 410 share_revoked, got %d: %s", revokedReveal.Code, revokedReveal.Body.String())
	}

	// List shares for account returns both
	listResp := call("GET", "/accounts/"+acc.ID+"/shares", nil, true)
	if listResp.Code != http.StatusOK {
		t.Fatalf("expected 200 listing shares, got %d", listResp.Code)
	}
	var list struct {
		Items []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"items"`
	}
	_ = json.Unmarshal(listResp.Body.Bytes(), &list)
	if len(list.Items) != 2 {
		t.Fatalf("expected 2 shares in list, got %d", len(list.Items))
	}

	// Deleting the account cascade-deletes shares
	if del := call("DELETE", "/accounts/"+acc.ID, nil, true); del.Code != http.StatusOK {
		t.Fatalf("delete account failed: %d", del.Code)
	}
	if afterDel := call("GET", "/shares/"+created2.ShareToken, nil, false); afterDel.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after account cascade delete, got %d", afterDel.Code)
	}
}
