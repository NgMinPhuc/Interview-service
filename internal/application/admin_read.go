package application

import (
	"context"
	"fmt"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// AdminListSessionsInput holds target user and pagination arguments for AdminListSessions.
type AdminListSessionsInput struct {
	UserID       string
	PageSize     int32
	PageToken    string
	StatusFilter *domain.SessionStatus
}

// AdminGetReportInput holds target session and projection view for AdminGetReport.
type AdminGetReportInput struct {
	SessionID string
	View      domain.ReportView
}

// AdminGetReportResult holds the role-scoped report projection and resolved view.
type AdminGetReportResult struct {
	Report domain.Report
	View   domain.ReportView
}

// AdminListSessions returns a keyset-paginated list of sessions belonging to in.UserID.
// Restricted strictly to callers holding the ADMIN role.
func (s *Service) AdminListSessions(ctx context.Context, in AdminListSessionsInput) (ListSessionsResult, error) {
	p, err := requirePrincipal(ctx)
	if err != nil {
		return ListSessionsResult{}, err
	}
	if !p.HasRole(domain.RoleAdmin) {
		return ListSessionsResult{}, fmt.Errorf("admin_list_sessions requires ADMIN role: %w", domain.ErrPermissionDenied)
	}
	if err := domain.ValidateID("user_id", in.UserID); err != nil {
		return ListSessionsResult{}, err
	}
	return s.listSessionsForUser(ctx, in.UserID, ListSessionsInput{
		PageSize:     in.PageSize,
		PageToken:    in.PageToken,
		StatusFilter: in.StatusFilter,
	})
}

// AdminGetReport retrieves a completed session's report projected for in.View
// and records a mandatory audit entry in report_access_log (ADR-0007).
// Restricted strictly to callers holding the ADMIN role.
func (s *Service) AdminGetReport(ctx context.Context, in AdminGetReportInput) (AdminGetReportResult, error) {
	p, err := requirePrincipal(ctx)
	if err != nil {
		return AdminGetReportResult{}, err
	}
	if !p.HasRole(domain.RoleAdmin) {
		return AdminGetReportResult{}, fmt.Errorf("admin_get_report requires ADMIN role: %w", domain.ErrPermissionDenied)
	}
	if err := domain.ValidateID("session_id", in.SessionID); err != nil {
		return AdminGetReportResult{}, err
	}
	if !in.View.Valid() {
		return AdminGetReportResult{}, domain.Invalid("view", "must be USER, ADMIN, or RECRUITER")
	}

	sess, err := s.repo.GetSession(ctx, in.SessionID)
	if err != nil {
		return AdminGetReportResult{}, err
	}
	if !sess.IsCompleted() {
		return AdminGetReportResult{}, fmt.Errorf("session %s is still active: %w", sess.ID, domain.ErrReportNotReady)
	}
	rep, err := s.repo.GetReport(ctx, sess.ID)
	if err != nil {
		return AdminGetReportResult{}, fmt.Errorf("get report: %w", err)
	}

	if err := s.repo.RecordReportAccess(ctx, domain.ReportAccessLog{
		AdminID:   p.UserID,
		SessionID: sess.ID,
		View:      in.View,
		At:        s.clock.Now().UTC(),
	}); err != nil {
		return AdminGetReportResult{}, fmt.Errorf("record report access: %w", err)
	}

	return AdminGetReportResult{
		Report: rep.Project(in.View),
		View:   in.View,
	}, nil
}
