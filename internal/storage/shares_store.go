package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Yueyanc/internet-resource-manager/internal/auth"
	"github.com/Yueyanc/internet-resource-manager/internal/storage/queries"
	"github.com/Yueyanc/internet-resource-manager/internal/vault"
)

var (
	ErrShareExpired   = errors.New("share link expired")
	ErrShareRevoked   = errors.New("share link revoked")
	ErrShareExhausted = errors.New("share link view limit reached")
)

const (
	ShareStatusActive    = "active"
	ShareStatusExpired   = "expired"
	ShareStatusRevoked   = "revoked"
	ShareStatusExhausted = "exhausted"
)

func ComputeShareStatus(share queries.AccountShare, now time.Time) string {
	if strings.TrimSpace(share.RevokedAt) != "" {
		return ShareStatusRevoked
	}
	if exp, err := time.Parse(time.RFC3339, share.ExpiresAt); err == nil && !now.UTC().Before(exp) {
		return ShareStatusExpired
	}
	if share.MaxViews > 0 && share.ViewCount >= share.MaxViews {
		return ShareStatusExhausted
	}
	return ShareStatusActive
}

func (s *Store) CreateAccountShare(ctx context.Context, accountID string, input vault.ShareCreateInput) (queries.AccountShare, string, error) {
	if _, err := s.GetAccount(ctx, accountID); err != nil {
		return queries.AccountShare{}, "", err
	}
	now := time.Now().UTC()
	expiresAt := now.Add(time.Duration(input.ExpiresInSeconds) * time.Second).UTC().Format(time.RFC3339)
	createdAt := now.Format(time.RFC3339)

	id := rand.Text()
	shareToken := rand.Text()
	tokenHash := auth.TokenHash(shareToken)
	passcodeHash := ""
	if input.Passcode != "" {
		passcodeHash = auth.HashPassword(input.Passcode)
	}

	row, err := s.queries.CreateAccountShare(ctx, queries.CreateAccountShareParams{
		ID:               id,
		AccountID:        accountID,
		TokenHash:        tokenHash,
		Label:            input.Label,
		Ciphertext:       input.Ciphertext,
		PasscodeHash:     passcodeHash,
		HasPassword:      boolInt(input.HasPassword),
		HasTotp:          boolInt(input.HasTotp),
		HasRecoveryCodes: boolInt(input.HasRecoveryCodes),
		MaxViews:         input.MaxViews,
		ExpiresAt:        expiresAt,
		CreatedAt:        createdAt,
	})
	if err != nil {
		return queries.AccountShare{}, "", err
	}
	return row, shareToken, nil
}

func (s *Store) ListAccountSharesByAccount(ctx context.Context, accountID string) ([]queries.AccountShare, error) {
	if _, err := s.GetAccount(ctx, accountID); err != nil {
		return nil, err
	}
	return s.queries.ListAccountSharesByAccount(ctx, accountID)
}

func (s *Store) GetAccountShareByToken(ctx context.Context, shareToken string) (queries.AccountShare, error) {
	token := strings.TrimSpace(shareToken)
	if token == "" || len(token) > 128 {
		return queries.AccountShare{}, ErrNotFound
	}
	row, err := s.queries.GetAccountShareByTokenHash(ctx, auth.TokenHash(token))
	if errors.Is(err, sql.ErrNoRows) {
		return queries.AccountShare{}, ErrNotFound
	}
	return row, err
}

func (s *Store) ConsumeAccountShare(ctx context.Context, shareToken string) (queries.AccountShare, error) {
	token := strings.TrimSpace(shareToken)
	if token == "" || len(token) > 128 {
		return queries.AccountShare{}, ErrNotFound
	}
	tokenHash := auth.TokenHash(token)
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)

	row, err := s.queries.ConsumeAccountShare(ctx, queries.ConsumeAccountShareParams{
		LastAccessedAt: nowStr,
		TokenHash:      tokenHash,
		ExpiresAt:      nowStr,
	})
	if err == nil {
		return row, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return queries.AccountShare{}, err
	}

	existing, lookupErr := s.queries.GetAccountShareByTokenHash(ctx, tokenHash)
	if errors.Is(lookupErr, sql.ErrNoRows) {
		return queries.AccountShare{}, ErrNotFound
	}
	if lookupErr != nil {
		return queries.AccountShare{}, lookupErr
	}
	switch ComputeShareStatus(existing, now) {
	case ShareStatusRevoked:
		return queries.AccountShare{}, ErrShareRevoked
	case ShareStatusExpired:
		return queries.AccountShare{}, ErrShareExpired
	case ShareStatusExhausted:
		return queries.AccountShare{}, ErrShareExhausted
	default:
		return queries.AccountShare{}, ErrShareExpired
	}
}

func (s *Store) RevokeAccountShare(ctx context.Context, id string) (queries.AccountShare, error) {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	row, err := s.queries.RevokeAccountShare(ctx, queries.RevokeAccountShareParams{
		RevokedAt: nowStr,
		ID:        id,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return queries.AccountShare{}, ErrNotFound
	}
	return row, err
}

func (s *Store) DeleteAccountShare(ctx context.Context, id string) error {
	n, err := s.queries.DeleteAccountShare(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
