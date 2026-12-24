// Package memory provides a thread-safe in-memory application.SessionRepo
// with CAS optimistic locking on state_version, used for tests and local fake dev.
package memory

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

const purgedUserTTL = time.Hour

// Repo is an in-memory implementation of application.SessionRepo.
type Repo struct {
	mu          sync.RWMutex
	sessions    map[string]domain.Session
	turns       map[string][]domain.Turn // sessionID -> turns
	reports     map[string]domain.Report // sessionID -> report
	purgedUsers map[string]time.Time     // userID -> purged_at
	accessLogs  []domain.ReportAccessLog
	clock       func() time.Time
}

// NewRepo constructs an empty in-memory SessionRepo.
func NewRepo() *Repo {
	return &Repo{
		sessions:    map[string]domain.Session{},
		turns:       map[string][]domain.Turn{},
		reports:     map[string]domain.Report{},
		purgedUsers: map[string]time.Time{},
		clock:       time.Now,
	}
}

// SetClock overrides the wall clock used for purge mark TTL checks in tests.
func (r *Repo) SetClock(fn func() time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if fn == nil {
		r.clock = time.Now
		return
	}
	r.clock = fn
}

func (r *Repo) CreateSession(_ context.Context, s domain.Session, initialTurn *domain.Turn) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clock().UTC()
	if purgedAt, purged := r.purgedUsers[s.UserID]; purged && now.Sub(purgedAt) < purgedUserTTL {
		return domain.ErrUserPurged
	}
	r.sessions[s.ID] = cloneSession(s)
	if initialTurn != nil {
		cp := *initialTurn
		cp.TurnNo = 0
		r.turns[s.ID] = []domain.Turn{cp}
	}
	return nil
}

func (r *Repo) GetSession(_ context.Context, sessionID string) (domain.Session, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.sessions[sessionID]
	if !ok {
		return domain.Session{}, domain.ErrSessionNotFound
	}
	return cloneSession(s), nil
}

func (r *Repo) GetTurnByRequestID(_ context.Context, sessionID, requestID string) (domain.Turn, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, t := range r.turns[sessionID] {
		if t.RequestID != "" && t.RequestID == requestID {
			return t, true, nil
		}
	}
	return domain.Turn{}, false, nil
}

func (r *Repo) SaveTurnAndSession(_ context.Context, expectedVersion int64, s domain.Session, turn domain.Turn) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.sessions[s.ID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	if cur.StateVersion != expectedVersion {
		return domain.ErrStateConflict
	}
	turn.TurnNo = int32(len(r.turns[s.ID]))
	r.turns[s.ID] = append(r.turns[s.ID], turn)
	r.sessions[s.ID] = cloneSession(s)
	return nil
}

func (r *Repo) CompleteSessionWithReport(_ context.Context, expectedVersion int64, s domain.Session, report domain.Report) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.sessions[s.ID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	if cur.StateVersion != expectedVersion {
		return domain.ErrStateConflict
	}
	r.sessions[s.ID] = cloneSession(s)
	r.reports[s.ID] = report
	return nil
}

func (r *Repo) MarkEvidenceSynced(_ context.Context, sessionID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.sessions[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	if !cur.EvidencePending {
		return nil
	}
	cur.EvidencePending = false
	r.sessions[sessionID] = cur
	return nil
}

func (r *Repo) MarkEvidenceRetry(_ context.Context, sessionID string, attempts int, nextAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.sessions[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	if !cur.EvidencePending || cur.EvidenceFailed {
		return nil
	}
	n := nextAt.UTC()
	cur.EvidenceAttempts = attempts
	cur.EvidenceNextAt = &n
	r.sessions[sessionID] = cur
	return nil
}

func (r *Repo) MarkEvidenceFailed(_ context.Context, sessionID string, attempts int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.sessions[sessionID]
	if !ok {
		return domain.ErrSessionNotFound
	}
	if !cur.EvidencePending || cur.EvidenceFailed {
		return nil
	}
	cur.EvidenceAttempts = attempts
	cur.EvidenceFailed = true
	r.sessions[sessionID] = cur
	return nil
}

func (r *Repo) ClaimPendingEvidenceSessions(_ context.Context, now time.Time, lease time.Duration, limit int) ([]domain.Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var due []domain.Session
	for _, s := range r.sessions {
		if !s.EvidencePending || s.EvidenceFailed {
			continue
		}
		if s.EvidenceNextAt != nil && s.EvidenceNextAt.After(now) {
			continue
		}
		due = append(due, s)
	}
	sort.Slice(due, func(i, j int) bool {
		if !due[i].StartedAt.Equal(due[j].StartedAt) {
			return due[i].StartedAt.Before(due[j].StartedAt)
		}
		return due[i].ID < due[j].ID
	})
	if limit > 0 && len(due) > limit {
		due = due[:limit]
	}
	leaseUntil := now.UTC().Add(lease)
	out := make([]domain.Session, 0, len(due))
	for _, s := range due {
		t := leaseUntil
		s.EvidenceNextAt = &t
		r.sessions[s.ID] = s
		out = append(out, cloneSession(s))
	}
	return out, nil
}

func (r *Repo) GetReport(_ context.Context, sessionID string) (domain.Report, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rep, ok := r.reports[sessionID]
	if !ok {
		return domain.Report{}, domain.ErrReportNotFound
	}
	return rep, nil
}

func (r *Repo) ListSessions(_ context.Context, userID string, filter application.ListSessionsFilter) (application.ListSessionsPage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var all []domain.Session
	for _, s := range r.sessions {
		if s.UserID != userID {
			continue
		}
		if filter.StatusFilter != nil && s.Status != *filter.StatusFilter {
			continue
		}
		all = append(all, cloneSession(s))
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].StartedAt.Equal(all[j].StartedAt) {
			return all[i].StartedAt.After(all[j].StartedAt)
		}
		return all[i].ID > all[j].ID
	})
	total := int32(len(all))

	var filtered []domain.Session
	for _, s := range all {
		if filter.Cursor != nil {
			if s.StartedAt.After(filter.Cursor.StartedAt) {
				continue
			}
			if s.StartedAt.Equal(filter.Cursor.StartedAt) && s.ID >= filter.Cursor.ID {
				continue
			}
		}
		filtered = append(filtered, s)
	}

	limit := int(filter.PageSize)
	hasMore := len(filtered) > limit
	if hasMore {
		filtered = filtered[:limit]
	}
	return application.ListSessionsPage{
		Sessions:  filtered,
		HasMore:   hasMore,
		TotalSize: total,
	}, nil
}

func (r *Repo) ListUserAskedCardIDs(_ context.Context, userID string) ([]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var cards []string
	for _, s := range r.sessions {
		if s.UserID == userID {
			cards = domain.MergeAskedCardIDs(cards, s.AskedCardIDs)
		}
	}
	return cards, nil
}

func (r *Repo) PurgeUser(_ context.Context, userID string) (int32, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clock().UTC()
	for uid, purgedAt := range r.purgedUsers {
		if now.Sub(purgedAt) >= purgedUserTTL {
			delete(r.purgedUsers, uid)
		}
	}
	r.purgedUsers[userID] = now
	var deleted int32
	for id, s := range r.sessions {
		if s.UserID == userID {
			delete(r.sessions, id)
			delete(r.turns, id)
			delete(r.reports, id)
			deleted++
		}
	}
	return deleted, nil
}

func (r *Repo) RecordReportAccess(_ context.Context, entry domain.ReportAccessLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry.ID = int64(len(r.accessLogs) + 1)
	entry.At = entry.At.UTC()
	r.accessLogs = append(r.accessLogs, entry)
	return nil
}

func (r *Repo) ListReportAccessLogs(_ context.Context, sessionID string) ([]domain.ReportAccessLog, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []domain.ReportAccessLog
	for _, e := range r.accessLogs {
		if sessionID == "" || e.SessionID == sessionID {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.After(out[j].At)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

func cloneSession(s domain.Session) domain.Session {
	s.State = slices.Clone(s.State)
	s.SkillScores = slices.Clone(s.SkillScores)
	s.OutOfKBSkills = slices.Clone(s.OutOfKBSkills)
	s.AskedCardIDs = slices.Clone(s.AskedCardIDs)
	if s.CompletedAt != nil {
		t := *s.CompletedAt
		s.CompletedAt = &t
	}
	if s.EvidenceNextAt != nil {
		t := *s.EvidenceNextAt
		s.EvidenceNextAt = &t
	}
	if s.CurrentQuestion != nil {
		q := *s.CurrentQuestion
		q.Sources = slices.Clone(q.Sources)
		s.CurrentQuestion = &q
	}
	return s
}
