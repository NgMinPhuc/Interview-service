package application

import (
	"context"
	"fmt"
	"strings"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

const (
	bearerPrefix   = "bearer "
	maxTokenLength = 8192
)

// Authenticator turns an Authorization header value into a verified Principal.
type Authenticator struct {
	verifier JWTVerifier
}

// NewAuthenticator builds an Authenticator backed by verifier.
func NewAuthenticator(v JWTVerifier) *Authenticator {
	return &Authenticator{verifier: v}
}

// Authenticate expects "Bearer <jwt>". It fails closed on missing, malformed, or
// unverified tokens and preserves the raw token on Principal for forwarding.
func (a *Authenticator) Authenticate(ctx context.Context, authorization string) (Principal, error) {
	if len(authorization) <= len(bearerPrefix) || !strings.EqualFold(authorization[:len(bearerPrefix)], bearerPrefix) {
		return Principal{}, fmt.Errorf("authorization header: %w", domain.ErrUnauthenticated)
	}
	token := strings.TrimSpace(authorization[len(bearerPrefix):])
	if token == "" || len(token) > maxTokenLength {
		return Principal{}, fmt.Errorf("bearer token: %w", domain.ErrUnauthenticated)
	}
	p, err := a.verifier.Verify(ctx, token)
	if err != nil {
		return Principal{}, fmt.Errorf("verify token: %w", err)
	}
	if p.UserID == "" {
		return Principal{}, fmt.Errorf("verify token: empty user id: %w", domain.ErrUnauthenticated)
	}
	p.RawToken = token
	return p, nil
}
