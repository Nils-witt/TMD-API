package oidc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// backchannelLogoutEvent in the "events" claim tells a logout token apart
// from any other JWT the provider signs for this client.
const backchannelLogoutEvent = "http://schemas.openid.net/event/backchannel-logout"

var _ usecase.LogoutTokenVerifier = (*Verifier)(nil)

type logoutTokenClaims struct {
	SID    string                     `json:"sid"`
	JTI    string                     `json:"jti"`
	Events map[string]json.RawMessage `json:"events"`
	// Nonce is kept raw so even "" or null is detectable: a logout token
	// must not carry one.
	Nonce json.RawMessage `json:"nonce"`
}

// VerifyLogoutToken validates a back-channel logout token as section 2.6 of
// OpenID Connect Back-Channel Logout 1.0 requires: signature, alg, iss, aud
// (the client ID), exp and iat, the logout event, a jti, sub or sid, and no
// nonce. Errors wrap domain.ErrInvalid.
func (v *Verifier) VerifyLogoutToken(ctx context.Context, rawToken string) (domain.ProviderLogout, error) {
	tok, err := v.logout.Verify(ctx, rawToken)
	if err != nil {
		return domain.ProviderLogout{}, fmt.Errorf("%w: logout token: %w", domain.ErrInvalid, err)
	}

	var claims logoutTokenClaims
	if err := tok.Claims(&claims); err != nil {
		return domain.ProviderLogout{}, fmt.Errorf("%w: logout token claims: %w", domain.ErrInvalid, err)
	}

	l, err := logoutFromClaims(tok.Issuer, tok.Subject, claims)
	if err != nil {
		return domain.ProviderLogout{}, fmt.Errorf("%w: logout token: %w", domain.ErrInvalid, err)
	}

	l.IssuedAt = tok.IssuedAt
	if l.IssuedAt.IsZero() {
		return domain.ProviderLogout{}, fmt.Errorf("%w: logout token: missing iat claim", domain.ErrInvalid)
	}

	return l, nil
}

func logoutFromClaims(issuer, subject string, claims logoutTokenClaims) (domain.ProviderLogout, error) {
	switch {
	case claims.JTI == "":
		return domain.ProviderLogout{}, errors.New("missing jti claim")
	case subject == "" && claims.SID == "":
		return domain.ProviderLogout{}, errors.New("neither sub nor sid claim present")
	case !isJSONObject(claims.Events[backchannelLogoutEvent]):
		return domain.ProviderLogout{}, errors.New("events claim lacks the back-channel logout event")
	case len(claims.Nonce) > 0:
		return domain.ProviderLogout{}, errors.New("nonce claim present")
	}

	return domain.ProviderLogout{
		ID: LogoutID(issuer, claims.JTI), Issuer: issuer, Subject: subject, SID: claims.SID,
	}, nil
}

// LogoutID is the ID of the logout announced by the token jti of issuer: the
// same in every service that receives it.
func LogoutID(issuer, jti string) string {
	sum := sha256.Sum256([]byte(issuer + "\x00" + jti))
	return hex.EncodeToString(sum[:])
}

func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}

	var obj map[string]json.RawMessage

	return json.Unmarshal(trimmed, &obj) == nil
}
