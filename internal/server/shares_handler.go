package server

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Yueyanc/internet-resource-manager/internal/auth"
	"github.com/Yueyanc/internet-resource-manager/internal/storage"
	"github.com/Yueyanc/internet-resource-manager/internal/storage/queries"
	"github.com/Yueyanc/internet-resource-manager/internal/vault"
	"github.com/go-chi/chi/v5"
)

type shareFailureBucket struct {
	failures int
	resetAt  time.Time
}

type shareHandler struct {
	store *storage.Store
	auth  *authHandler

	mu       sync.Mutex
	attempts map[string]*shareFailureBucket
}

func newShareHandler(store *storage.Store, authentication *authHandler) *shareHandler {
	return &shareHandler{
		store:    store,
		auth:     authentication,
		attempts: make(map[string]*shareFailureBucket),
	}
}

type accountShareResponse struct {
	ID               string `json:"id"`
	AccountID        string `json:"accountId"`
	Label            string `json:"label"`
	Status           string `json:"status"`
	RequiresPasscode bool   `json:"requiresPasscode"`
	HasPassword      bool   `json:"hasPassword"`
	HasTotp          bool   `json:"hasTotp"`
	HasRecoveryCodes bool   `json:"hasRecoveryCodes"`
	MaxViews         int64  `json:"maxViews"`
	ViewCount        int64  `json:"viewCount"`
	ExpiresAt        string `json:"expiresAt"`
	RevokedAt        string `json:"revokedAt"`
	LastAccessedAt   string `json:"lastAccessedAt"`
	CreatedAt        string `json:"createdAt"`
}

type publicShareMetaResponse struct {
	Status           string `json:"status"`
	RequiresPasscode bool   `json:"requiresPasscode"`
	HasPassword      bool   `json:"hasPassword"`
	HasTotp          bool   `json:"hasTotp"`
	HasRecoveryCodes bool   `json:"hasRecoveryCodes"`
	MaxViews         int64  `json:"maxViews"`
	ViewCount        int64  `json:"viewCount"`
	ExpiresAt        string `json:"expiresAt"`
	CreatedAt        string `json:"createdAt"`
}

type publicShareRevealResponse struct {
	Ciphertext       string `json:"ciphertext"`
	HasPassword      bool   `json:"hasPassword"`
	HasTotp          bool   `json:"hasTotp"`
	HasRecoveryCodes bool   `json:"hasRecoveryCodes"`
	MaxViews         int64  `json:"maxViews"`
	ViewCount        int64  `json:"viewCount"`
	ExpiresAt        string `json:"expiresAt"`
	CreatedAt        string `json:"createdAt"`
}

func accountShareDTO(v queries.AccountShare, now time.Time) accountShareResponse {
	return accountShareResponse{
		ID:               v.ID,
		AccountID:        v.AccountID,
		Label:            v.Label,
		Status:           storage.ComputeShareStatus(v, now),
		RequiresPasscode: strings.TrimSpace(v.PasscodeHash) != "",
		HasPassword:      v.HasPassword != 0,
		HasTotp:          v.HasTotp != 0,
		HasRecoveryCodes: v.HasRecoveryCodes != 0,
		MaxViews:         v.MaxViews,
		ViewCount:        v.ViewCount,
		ExpiresAt:        v.ExpiresAt,
		RevokedAt:        v.RevokedAt,
		LastAccessedAt:   v.LastAccessedAt,
		CreatedAt:        v.CreatedAt,
	}
}

func publicShareMetaDTO(v queries.AccountShare, now time.Time) publicShareMetaResponse {
	return publicShareMetaResponse{
		Status:           storage.ComputeShareStatus(v, now),
		RequiresPasscode: strings.TrimSpace(v.PasscodeHash) != "",
		HasPassword:      v.HasPassword != 0,
		HasTotp:          v.HasTotp != 0,
		HasRecoveryCodes: v.HasRecoveryCodes != 0,
		MaxViews:         v.MaxViews,
		ViewCount:        v.ViewCount,
		ExpiresAt:        v.ExpiresAt,
		CreatedAt:        v.CreatedAt,
	}
}

func setPublicShareHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
}

func (h *shareHandler) checkRateLimit(key string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if len(h.attempts) > 512 {
		for k, b := range h.attempts {
			if now.After(b.resetAt) {
				delete(h.attempts, k)
			}
		}
	}
	b, ok := h.attempts[key]
	if !ok {
		return true
	}
	if now.After(b.resetAt) {
		delete(h.attempts, key)
		return true
	}
	return b.failures < 5
}

func (h *shareHandler) recordFailure(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	b, ok := h.attempts[key]
	if !ok || now.After(b.resetAt) {
		h.attempts[key] = &shareFailureBucket{
			failures: 1,
			resetAt:  now.Add(time.Minute),
		}
		return
	}
	b.failures++
	b.resetAt = now.Add(time.Minute)
}

func (h *shareHandler) clearFailures(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.attempts, key)
}

func (h *shareHandler) privateRoutes(r chi.Router) {
	r.Get("/accounts/{id}/shares", func(w http.ResponseWriter, r *http.Request) {
		rows, err := h.store.ListAccountSharesByAccount(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			resourceError(w, err)
			return
		}
		now := time.Now().UTC()
		items := make([]accountShareResponse, 0, len(rows))
		for _, row := range rows {
			items = append(items, accountShareDTO(row, now))
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	r.Post("/accounts/{id}/shares", func(w http.ResponseWriter, r *http.Request) {
		var input vault.ShareCreateInput
		if !decodeJSON(w, r, &input) {
			return
		}
		if err := input.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_share", err.Error())
			return
		}
		row, token, err := h.store.CreateAccountShare(r.Context(), chi.URLParam(r, "id"), input)
		if err != nil {
			resourceError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"share":      accountShareDTO(row, time.Now().UTC()),
			"shareToken": token,
		})
	})

	r.Post("/shares/{id}/revoke", func(w http.ResponseWriter, r *http.Request) {
		row, err := h.store.RevokeAccountShare(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			resourceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, accountShareDTO(row, time.Now().UTC()))
	})

	r.Delete("/shares/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := h.store.DeleteAccountShare(r.Context(), chi.URLParam(r, "id")); err != nil {
			resourceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
	})
}

func (h *shareHandler) publicRoutes(r chi.Router) {
	r.Get("/shares/{token}", func(w http.ResponseWriter, r *http.Request) {
		setPublicShareHeaders(w)
		row, err := h.store.GetAccountShareByToken(r.Context(), chi.URLParam(r, "token"))
		if err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				writeError(w, http.StatusNotFound, "share_not_found", "分享链接不存在或已被删除")
				return
			}
			internalError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, publicShareMetaDTO(row, time.Now().UTC()))
	})

	r.Post("/shares/{token}/reveal", func(w http.ResponseWriter, r *http.Request) {
		setPublicShareHeaders(w)
		token := strings.TrimSpace(chi.URLParam(r, "token"))
		var input struct {
			Passcode string `json:"passcode"`
		}
		if r.ContentLength > 0 {
			if !decodeJSON(w, r, &input) {
				return
			}
		}

		rateKey := h.auth.clientIP(r) + ":" + auth.TokenHash(token)
		if !h.checkRateLimit(rateKey) {
			w.Header().Set("Retry-After", "60")
			writeError(w, http.StatusTooManyRequests, "rate_limited", "尝试次数过多，请在 60 秒后重试")
			return
		}

		share, err := h.store.GetAccountShareByToken(r.Context(), token)
		if err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				writeError(w, http.StatusNotFound, "share_not_found", "分享链接不存在或已被删除")
				return
			}
			internalError(w, err)
			return
		}

		now := time.Now().UTC()
		switch storage.ComputeShareStatus(share, now) {
		case storage.ShareStatusRevoked:
			writeError(w, http.StatusGone, "share_revoked", "该分享链接已被分享者撤销")
			return
		case storage.ShareStatusExpired:
			writeError(w, http.StatusGone, "share_expired", "该分享链接已过期")
			return
		case storage.ShareStatusExhausted:
			writeError(w, http.StatusGone, "share_exhausted", "该分享链接已达到最大查看次数")
			return
		}

		if strings.TrimSpace(share.PasscodeHash) != "" {
			cleanPasscode := strings.TrimSpace(input.Passcode)
			if cleanPasscode == "" || len(cleanPasscode) > 128 || !auth.VerifyPassword(cleanPasscode, share.PasscodeHash) {
				h.recordFailure(rateKey)
				writeError(w, http.StatusForbidden, "invalid_passcode", "访问提取码不正确")
				return
			}
			h.clearFailures(rateKey)
		}

		consumed, err := h.store.ConsumeAccountShare(r.Context(), token)
		if err != nil {
			switch {
			case errors.Is(err, storage.ErrNotFound):
				writeError(w, http.StatusNotFound, "share_not_found", "分享链接不存在或已被删除")
			case errors.Is(err, storage.ErrShareRevoked):
				writeError(w, http.StatusGone, "share_revoked", "该分享链接已被分享者撤销")
			case errors.Is(err, storage.ErrShareExpired):
				writeError(w, http.StatusGone, "share_expired", "该分享链接已过期")
			case errors.Is(err, storage.ErrShareExhausted):
				writeError(w, http.StatusGone, "share_exhausted", "该分享链接已达到最大查看次数")
			default:
				internalError(w, err)
			}
			return
		}

		writeJSON(w, http.StatusOK, publicShareRevealResponse{
			Ciphertext:       consumed.Ciphertext,
			HasPassword:      consumed.HasPassword != 0,
			HasTotp:          consumed.HasTotp != 0,
			HasRecoveryCodes: consumed.HasRecoveryCodes != 0,
			MaxViews:         consumed.MaxViews,
			ViewCount:        consumed.ViewCount,
			ExpiresAt:        consumed.ExpiresAt,
			CreatedAt:        consumed.CreatedAt,
		})
	})
}
