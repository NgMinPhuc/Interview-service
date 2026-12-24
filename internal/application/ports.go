// Package application implements the Interview service use cases and defines
// the outbound port interfaces implemented by infrastructure adapters.
package application

import (
	"context"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// JWTVerifier verifies an RS256 bearer JWT and extracts the caller's Principal.
type JWTVerifier interface {
	Verify(ctx context.Context, token string) (Principal, error)
}

// ServiceTokenProvider issues/caches an internal service JWT (via Identity
// IssueServiceToken) used by background workers such as evidence retry.
type ServiceTokenProvider interface {
	ServiceToken(ctx context.Context) (string, error)
	// Invalidate drops any cached token so the next ServiceToken call fetches a fresh one.
	Invalidate()
}

// Clock provides the current UTC time.
type Clock interface {
	Now() time.Time
}

// Rand yields uniform floats in [0,1), used for retry jitter.
type Rand interface {
	Float64() float64
}

// IDGenerator produces unique identifiers for new sessions and questions.
type IDGenerator interface {
	NewID() string
}

// ReportCodec encodes a domain.Report to canonical protobuf bytes for storage.
type ReportCodec interface {
	MarshalReport(r domain.Report) ([]byte, error)
}

// SessionCursor is the decoded keyset pagination cursor for ListSessions.
type SessionCursor struct {
	StartedAt time.Time
	ID        string
}

// ListSessionsFilter specifies pagination and optional status filter.
type ListSessionsFilter struct {
	PageSize     int32
	Cursor       *SessionCursor
	StatusFilter *domain.SessionStatus
}

// ListSessionsPage is the repository response for ListSessions.
type ListSessionsPage struct {
	Sessions  []domain.Session
	HasMore   bool
	TotalSize int32
}

// SessionRepo is the persistence port for sessions, turns, and reports.
type SessionRepo interface {
	CreateSession(ctx context.Context, s domain.Session, initialTurn *domain.Turn) error
	GetSession(ctx context.Context, sessionID string) (domain.Session, error)
	GetTurnByRequestID(ctx context.Context, sessionID, requestID string) (domain.Turn, bool, error)
	// SaveTurnAndSession atomically inserts the turn and updates the session using
	// optimistic locking (WHERE id = $1 AND state_version = expectedVersion).
	// Returns domain.ErrStateConflict if the version no longer matches.
	SaveTurnAndSession(ctx context.Context, expectedVersion int64, s domain.Session, turn domain.Turn) error
	// CompleteSessionWithReport atomically marks the session COMPLETED (CAS on
	// expectedVersion) and inserts/upserts the session report.
	CompleteSessionWithReport(ctx context.Context, expectedVersion int64, s domain.Session, report domain.Report) error
	MarkEvidenceSynced(ctx context.Context, sessionID string) error
	// MarkEvidenceRetry records a failed push: attempts made and the earliest next attempt.
	MarkEvidenceRetry(ctx context.Context, sessionID string, attempts int, nextAt time.Time) error
	// MarkEvidenceFailed abandons the push (permanent error or attempts exhausted).
	MarkEvidenceFailed(ctx context.Context, sessionID string, attempts int) error
	// ClaimPendingEvidenceSessions atomically leases up to limit sessions that are
	// evidence_pending AND NOT evidence_failed AND (evidence_next_at IS NULL OR
	// evidence_next_at <= now) by setting evidence_next_at = now+lease, and returns
	// them oldest started_at first. Concurrent claimers never receive the same row.
	ClaimPendingEvidenceSessions(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]domain.Session, error)
	GetReport(ctx context.Context, sessionID string) (domain.Report, error)
	ListSessions(ctx context.Context, userID string, filter ListSessionsFilter) (ListSessionsPage, error)
	ListUserAskedCardIDs(ctx context.Context, userID string) ([]string, error)
	PurgeUser(ctx context.Context, userID string) (int32, error)
	RecordReportAccess(ctx context.Context, entry domain.ReportAccessLog) error
	ListReportAccessLogs(ctx context.Context, sessionID string) ([]domain.ReportAccessLog, error)
}

// AIInitSessionReq is the input to AI SessionService.InitSession.
type AIInitSessionReq struct {
	SessionID              string
	Profile                domain.CandidateProfile
	PreviouslyAskedCardIDs []string
	MaxTurns               int32
}

// AIInitSessionResp is the output of AI SessionService.InitSession.
type AIInitSessionResp struct {
	State         []byte
	SchemaVersion uint32
	MaxTurns      int32
	FirstQuestion *domain.QuestionPrompt
	InitialScores []domain.SkillScoreSummary
	OutOfKBSkills []domain.SkillRef
	AskedCardIDs  []string
}

// AIConductTurnReq is the input to AI SessionService.ConductTurn.
type AIConductTurnReq struct {
	RequestID  string
	State      []byte
	AnswerText string
}

// AIConductTurnResp is the output of AI SessionService.ConductTurn.
type AIConductTurnResp struct {
	State           []byte
	SchemaVersion   uint32
	GuardVerdict    domain.GuardVerdict
	GuardMessage    string
	Action          domain.PolicyAction
	Grading         *domain.TurnGrading
	NextQuestion    *domain.QuestionPrompt
	SkillScores     []domain.SkillScoreSummary
	SessionFinished bool
	AskedCardIDs    []string
}

// AIBuildReportReq is the input to AI SessionService.BuildReport.
type AIBuildReportReq struct {
	State []byte
}

// AIBuildReportResp is the output of AI SessionService.BuildReport.
type AIBuildReportResp struct {
	SessionID     string
	OverallScore  float64
	Skills        []domain.SkillReport
	OutOfKBSkills []domain.SkillRef
	TotalTurns    int32
	Record        *domain.ReportRecord
}

// AIClient is the outbound port to AI-service's stateless SessionService.
type AIClient interface {
	InitSession(ctx context.Context, req AIInitSessionReq) (AIInitSessionResp, error)
	ConductTurn(ctx context.Context, req AIConductTurnReq) (AIConductTurnResp, error)
	BuildReport(ctx context.Context, req AIBuildReportReq) (AIBuildReportResp, error)
}

// CVPushEvidenceReq is the input to CV-service PushSessionEvidence.
type CVPushEvidenceReq struct {
	SessionID string
	CVID      string
	JDID      string
	Evidences []domain.NuggetEvidence
}

// CVClient is the outbound port to CV-service.
type CVClient interface {
	GetProfile(ctx context.Context, cvID, jdID string) (domain.CandidateProfile, error)
	PushSessionEvidence(ctx context.Context, req CVPushEvidenceReq) (uint32, error)
}
