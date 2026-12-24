package application

import (
	"context"
	"fmt"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// PurgeUserResult holds the count of deleted sessions and timestamp.
type PurgeUserResult struct {
	DeletedSessions int32
	PurgedAt        time.Time
}

// PurgeUser deletes all interview sessions, turns, and reports belonging to userID.
// Restricted to callers holding the SERVICE or ADMIN role; idempotent when the
// user has no sessions.
func (s *Service) PurgeUser(ctx context.Context, userID string) (PurgeUserResult, error) {
	p, err := requirePrincipal(ctx)
	if err != nil {
		return PurgeUserResult{}, err
	}
	if !p.HasRole(domain.RoleService) && !p.HasRole(domain.RoleAdmin) {
		return PurgeUserResult{}, fmt.Errorf("purge_user requires SERVICE or ADMIN role: %w", domain.ErrPermissionDenied)
	}
	if err := domain.ValidateID("user_id", userID); err != nil {
		return PurgeUserResult{}, err
	}
	deleted, err := s.repo.PurgeUser(ctx, userID)
	if err != nil {
		return PurgeUserResult{}, fmt.Errorf("purge user: %w", err)
	}
	return PurgeUserResult{
		DeletedSessions: deleted,
		PurgedAt:        s.clock.Now().UTC(),
	}, nil
}
