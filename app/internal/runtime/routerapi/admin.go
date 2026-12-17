package routerapi

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// AdminFlow gets a short-lived admin token through the device-authorization flow (auth.md §4.1).
// The token is returned to the caller and never written anywhere.
type AdminFlow struct {
	API   *Client // authenticated with the laptop's device token
	Clock contract.Clock
	// PollInterval defaults to cliPollIntervalMs (auth.md §4.1).
	PollInterval time.Duration
	// Show prints the user code and the verify URL for the owner.
	Show func(req contract.AdminTokenRequest)
}

// AdminToken is an admin token held in memory.
type AdminToken struct {
	Token     string
	ExpiresAt time.Time
}

// Run creates a request, shows it, and polls until the owner approves, denies or it expires.
func (f AdminFlow) Run(ctx context.Context, purpose string) (AdminToken, error) {
	purpose = strings.TrimSpace(purpose)
	if n := utf8.RuneCountInString(purpose); n < 1 || n > 80 {
		return AdminToken{}, contract.NewError(contract.CodeInvalidRequest, "purpose must be 1-80 characters")
	}
	clock := f.Clock
	if clock == nil {
		clock = contract.SystemClock
	}
	interval := f.PollInterval
	if interval <= 0 {
		interval = time.Duration(contract.CliPollIntervalMs) * time.Millisecond
	}
	req, err := f.API.CreateAdminTokenRequest(ctx, purpose)
	if err != nil {
		return AdminToken{}, err
	}
	if f.Show != nil {
		f.Show(req)
	}
	ticker := clock.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return AdminToken{}, ctx.Err()
		case <-ticker.C():
		}
		cur, err := f.API.GetAdminTokenRequest(ctx, req.RequestID)
		if err != nil {
			if contract.IsCode(err, contract.CodeExpired) || contract.IsCode(err, contract.CodeNotFound) {
				return AdminToken{}, contract.NewError(contract.CodeExpired, "the approval request expired; run the command again")
			}
			var e *contract.Error
			if errors.As(err, &e) && !e.Retryable {
				return AdminToken{}, err
			}
			continue
		}
		switch cur.State {
		case "delivered":
			if cur.Token == "" {
				return AdminToken{}, contract.NewError(contract.CodeInvalidState, "the admin token was already delivered to another reader")
			}
			if !strings.HasPrefix(cur.Token, contract.TokenPrefixAdmin) {
				return AdminToken{}, contract.NewError(contract.CodeInternal, "router returned a malformed admin token")
			}
			exp := clock.Now().Add(time.Duration(contract.AdminTokenTtlMs) * time.Millisecond)
			if cur.TokenExpiresAt != nil {
				exp = time.UnixMilli(*cur.TokenExpiresAt)
			}
			return AdminToken{Token: cur.Token, ExpiresAt: exp}, nil
		case "denied":
			return AdminToken{}, contract.NewError(contract.CodeForbidden, "the owner denied the request")
		case "expired":
			return AdminToken{}, contract.NewError(contract.CodeExpired, "the approval request expired; run the command again")
		}
		if cur.ExpiresAt > 0 && clock.Now().UnixMilli() > cur.ExpiresAt {
			return AdminToken{}, contract.NewError(contract.CodeExpired, "the approval request expired; run the command again")
		}
	}
}
