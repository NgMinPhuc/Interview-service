package auth

import (
	"context"
	"fmt"
	"strings"

	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// FakeVerifier accepts development tokens of the form "dev:<user_id>" or
// "dev:<user_id>:<role>" (e.g. "dev:user-1" or "dev:identity-svc:SERVICE").
// Refused in production by config.Load.
type FakeVerifier struct{}

func (FakeVerifier) Verify(_ context.Context, token string) (application.Principal, error) {
	if !strings.HasPrefix(token, "dev:") {
		return application.Principal{}, fmt.Errorf("fake verifier expects dev:<user_id>: %w", domain.ErrUnauthenticated)
	}
	rest := strings.TrimPrefix(token, "dev:")
	parts := strings.Split(rest, ":")
	userID := strings.TrimSpace(parts[0])
	if userID == "" {
		return application.Principal{}, fmt.Errorf("empty dev user id: %w", domain.ErrUnauthenticated)
	}
	role := domain.RoleCandidate
	if len(parts) > 1 && strings.TrimSpace(parts[1]) != "" {
		if parsed := normalizeRole(parts[1]); parsed != domain.RoleUnspecified {
			role = parsed
		}
	}
	return application.Principal{
		UserID: userID,
		Roles:  []domain.Role{role},
	}, nil
}

// FakeServiceTokenProvider returns a static dev service token.
type FakeServiceTokenProvider struct{}

func (FakeServiceTokenProvider) ServiceToken(_ context.Context) (string, error) {
	return "dev:interview-service:SERVICE", nil
}

// Invalidate is a no-op: the fake token is static.
func (FakeServiceTokenProvider) Invalidate() {}
