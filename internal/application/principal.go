package application

import (
	"context"
	"slices"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// Principal represents the authenticated caller extracted from a verified JWT.
type Principal struct {
	UserID   string
	Roles    []domain.Role
	RawToken string // incoming bearer JWT forwarded to downstream AI/CV calls
}

// HasRole reports whether the principal holds the given role.
func (p Principal) HasRole(r domain.Role) bool {
	return slices.Contains(p.Roles, r)
}

type principalKey struct{}

// WithPrincipal stores the authenticated caller in ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the authenticated caller, if any.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok && p.UserID != ""
}

// RawTokenFrom returns the bearer JWT carried by the caller in ctx, or "".
func RawTokenFrom(ctx context.Context) string {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return ""
	}
	return p.RawToken
}
