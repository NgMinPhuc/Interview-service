package application

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

const (
	defaultPageSize int32 = 20
	maxPageSize     int32 = 100
)

// GetSession retrieves an owned session.
func (s *Service) GetSession(ctx context.Context, sessionID string) (domain.Session, error) {
	sess, _, err := s.loadOwnedSession(ctx, sessionID)
	return sess, err
}

// GetReport retrieves the report for a completed, owned session.
func (s *Service) GetReport(ctx context.Context, sessionID string) (domain.Report, error) {
	sess, _, err := s.loadOwnedSession(ctx, sessionID)
	if err != nil {
		return domain.Report{}, err
	}
	if !sess.IsCompleted() {
		return domain.Report{}, fmt.Errorf("session %s is still active: %w", sess.ID, domain.ErrReportNotReady)
	}
	rep, err := s.repo.GetReport(ctx, sess.ID)
	if err != nil {
		return domain.Report{}, fmt.Errorf("get report: %w", err)
	}
	return rep.Project(domain.ReportViewUser), nil
}

// ListSessionsInput holds pagination and filter arguments for ListSessions.
type ListSessionsInput struct {
	PageSize     int32
	PageToken    string
	StatusFilter *domain.SessionStatus
}

// ListSessionsResult holds a page of sessions and pagination metadata.
type ListSessionsResult struct {
	Sessions      []domain.Session
	NextPageToken string
	TotalSize     int32
}

type pageTokenPayload struct {
	StartedAtUnixNano int64  `json:"t"`
	ID                string `json:"id"`
}

// ListSessions returns a keyset-paginated list of the authenticated user's sessions.
func (s *Service) ListSessions(ctx context.Context, in ListSessionsInput) (ListSessionsResult, error) {
	p, err := requirePrincipal(ctx)
	if err != nil {
		return ListSessionsResult{}, err
	}
	return s.listSessionsForUser(ctx, p.UserID, in)
}

func (s *Service) listSessionsForUser(ctx context.Context, userID string, in ListSessionsInput) (ListSessionsResult, error) {
	size := in.PageSize
	if size <= 0 {
		size = defaultPageSize
	}
	if size > maxPageSize {
		size = maxPageSize
	}
	if err := domain.ValidateNoNUL("page_token", in.PageToken); err != nil {
		return ListSessionsResult{}, err
	}
	var cursor *SessionCursor
	if in.PageToken != "" {
		c, err := decodePageToken(in.PageToken)
		if err != nil {
			return ListSessionsResult{}, domain.Invalid("page_token", "malformed cursor")
		}
		cursor = &c
	}
	statusFilter := in.StatusFilter
	if statusFilter != nil && *statusFilter == domain.SessionStatusUnspecified {
		statusFilter = nil
	}

	page, err := s.repo.ListSessions(ctx, userID, ListSessionsFilter{
		PageSize:     size,
		Cursor:       cursor,
		StatusFilter: statusFilter,
	})
	if err != nil {
		return ListSessionsResult{}, fmt.Errorf("list sessions: %w", err)
	}

	var nextToken string
	if page.HasMore && len(page.Sessions) > 0 {
		last := page.Sessions[len(page.Sessions)-1]
		nextToken = encodePageToken(SessionCursor{StartedAt: last.StartedAt, ID: last.ID})
	}
	return ListSessionsResult{
		Sessions:      page.Sessions,
		NextPageToken: nextToken,
		TotalSize:     page.TotalSize,
	}, nil
}

func encodePageToken(c SessionCursor) string {
	b, _ := json.Marshal(pageTokenPayload{
		StartedAtUnixNano: c.StartedAt.UTC().UnixNano(),
		ID:                c.ID,
	})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodePageToken(tok string) (SessionCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return SessionCursor{}, err
	}
	var p pageTokenPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return SessionCursor{}, err
	}
	if p.ID == "" || p.StartedAtUnixNano == 0 {
		return SessionCursor{}, fmt.Errorf("incomplete cursor")
	}
	return SessionCursor{
		StartedAt: time.Unix(0, p.StartedAtUnixNano).UTC(),
		ID:        p.ID,
	}, nil
}
