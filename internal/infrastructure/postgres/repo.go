package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/codec"
)

const purgedUserTTL = time.Hour

// RepoOption configures optional behavior on Repo.
type RepoOption func(*Repo)

// WithStateCipher enables AES-256-GCM encryption at rest for sessions.state.
func WithStateCipher(c *StateCipher) RepoOption {
	return func(r *Repo) { r.stateCipher = c }
}

// Repo implements application.SessionRepo on PostgreSQL using pgx.
type Repo struct {
	pool        *pgxpool.Pool
	codec       codec.ProtoReportCodec
	stateCipher *StateCipher
}

// NewRepo constructs a Postgres SessionRepo backed by pool.
func NewRepo(pool *pgxpool.Pool, opts ...RepoOption) *Repo {
	r := &Repo{pool: pool}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// CreateSession inserts a new session and its optional opening turn in a single transaction.
func (r *Repo) CreateSession(ctx context.Context, s domain.Session, initialTurn *domain.Turn) error {
	curQ, err := marshalNullableJSON(s.CurrentQuestion)
	if err != nil {
		return fmt.Errorf("marshal current_question: %w", err)
	}
	scoresJSON, err := marshalSliceJSON(s.SkillScores)
	if err != nil {
		return fmt.Errorf("marshal skill_scores: %w", err)
	}
	outKBJSON, err := marshalSliceJSON(s.OutOfKBSkills)
	if err != nil {
		return fmt.Errorf("marshal out_of_kb_skills: %w", err)
	}
	asked := s.AskedCardIDs
	if asked == nil {
		asked = []string{}
	}
	stateBytes, err := r.stateCipher.Encrypt(s.ID, s.State)
	if err != nil {
		return fmt.Errorf("encrypt session state: %w", err)
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize against concurrent PurgeUser for the same user_id so no orphan
	// session can be inserted in the window between purge and start.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, s.UserID); err != nil {
		return fmt.Errorf("lock user for create session: %w", err)
	}
	var purged bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM purged_users WHERE user_id = $1 AND purged_at > $2)`, s.UserID, time.Now().UTC().Add(-purgedUserTTL)).Scan(&purged); err != nil {
		return fmt.Errorf("check purged user: %w", err)
	}
	if purged {
		return domain.ErrUserPurged
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO sessions (
			id, user_id, cv_id, jd_id, target_level, status,
			state, state_version, schema_version, turn_count, max_turns, overall_score,
			evidence_pending, current_question, skill_scores, out_of_kb_skills,
			asked_card_ids, started_at, completed_at
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10, $11, $12,
			$13, $14, $15, $16,
			$17, $18, $19
		)`,
		s.ID, s.UserID, s.CVID, s.JDID, int16(s.TargetLevel), int16(s.Status),
		stateBytes, s.StateVersion, int32(s.SchemaVersion), s.TurnCount, s.MaxTurns, s.OverallScore,
		s.EvidencePending, curQ, scoresJSON, outKBJSON,
		asked, s.StartedAt.UTC(), s.CompletedAt,
	)
	if err != nil {
		return fmt.Errorf("insert session: %w", err)
	}

	if initialTurn != nil {
		if err := insertTurnTx(ctx, tx, 0, *initialTurn); err != nil {
			return err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit create session: %w", err)
	}
	return nil
}

// GetSession retrieves a session by ID.
func (r *Repo) GetSession(ctx context.Context, sessionID string) (domain.Session, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, user_id, cv_id, jd_id, target_level, status,
		       state, state_version, schema_version, turn_count, max_turns, overall_score,
		       evidence_pending, evidence_attempts, evidence_next_at, evidence_failed,
		       current_question, skill_scores, out_of_kb_skills,
		       asked_card_ids, started_at, completed_at
		FROM sessions
		WHERE id = $1`, sessionID)
	return r.scanSession(row)
}

// GetTurnByRequestID looks up a previously recorded turn by its idempotency request_id.
func (r *Repo) GetTurnByRequestID(ctx context.Context, sessionID, requestID string) (domain.Turn, bool, error) {
	if requestID == "" {
		return domain.Turn{}, false, nil
	}
	row := r.pool.QueryRow(ctx, `
		SELECT session_id, turn_no, COALESCE(request_id, ''), question, answer_text,
		       guard_verdict, guard_message, grading, next_question, skill_scores,
		       session_status, is_completed, created_at
		FROM turns
		WHERE session_id = $1 AND request_id = $2`, sessionID, requestID)

	var (
		t            domain.Turn
		qBytes       []byte
		verdict      int16
		gradingBytes []byte
		nextQBytes   []byte
		scoresBytes  []byte
		sessStatus   int16
	)
	err := row.Scan(
		&t.SessionID, &t.TurnNo, &t.RequestID, &qBytes, &t.AnswerText,
		&verdict, &t.GuardMessage, &gradingBytes, &nextQBytes, &scoresBytes,
		&sessStatus, &t.IsCompleted, &t.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Turn{}, false, nil
	}
	if err != nil {
		return domain.Turn{}, false, fmt.Errorf("scan turn: %w", err)
	}
	t.GuardVerdict = domain.GuardVerdict(verdict)
	t.SessionStatus = domain.SessionStatus(sessStatus)
	t.CreatedAt = t.CreatedAt.UTC()
	if len(qBytes) > 0 {
		var q domain.QuestionPrompt
		if err := json.Unmarshal(qBytes, &q); err != nil {
			return domain.Turn{}, false, fmt.Errorf("unmarshal turn question: %w", err)
		}
		t.Question = &q
	}
	if len(gradingBytes) > 0 {
		var g domain.TurnGrading
		if err := json.Unmarshal(gradingBytes, &g); err != nil {
			return domain.Turn{}, false, fmt.Errorf("unmarshal turn grading: %w", err)
		}
		t.Grading = &g
	}
	if len(nextQBytes) > 0 {
		var nq domain.QuestionPrompt
		if err := json.Unmarshal(nextQBytes, &nq); err != nil {
			return domain.Turn{}, false, fmt.Errorf("unmarshal turn next_question: %w", err)
		}
		t.NextQuestion = &nq
	}
	if len(scoresBytes) > 0 {
		if err := json.Unmarshal(scoresBytes, &t.SkillScores); err != nil {
			return domain.Turn{}, false, fmt.Errorf("unmarshal turn skill_scores: %w", err)
		}
	}
	return t, true, nil
}

// SaveTurnAndSession atomically updates the session with optimistic locking on
// state_version and inserts the new turn record.
func (r *Repo) SaveTurnAndSession(ctx context.Context, expectedVersion int64, s domain.Session, turn domain.Turn) error {
	curQ, err := marshalNullableJSON(s.CurrentQuestion)
	if err != nil {
		return fmt.Errorf("marshal current_question: %w", err)
	}
	scoresJSON, err := marshalSliceJSON(s.SkillScores)
	if err != nil {
		return fmt.Errorf("marshal skill_scores: %w", err)
	}
	asked := s.AskedCardIDs
	if asked == nil {
		asked = []string{}
	}

	stateBytes, err := r.stateCipher.Encrypt(s.ID, s.State)
	if err != nil {
		return fmt.Errorf("encrypt session state: %w", err)
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE sessions
		SET state = $2,
		    state_version = $3,
		    schema_version = $4,
		    turn_count = $5,
		    current_question = $6,
		    skill_scores = $7,
		    asked_card_ids = $8
		WHERE id = $1 AND state_version = $9`,
		s.ID, stateBytes, s.StateVersion, int32(s.SchemaVersion), s.TurnCount,
		curQ, scoresJSON, asked, expectedVersion,
	)
	if err != nil {
		return fmt.Errorf("update session cas: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return casMissError(ctx, tx, s.ID)
	}

	var nextTurnNo int32
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(turn_no), -1) + 1 FROM turns WHERE session_id = $1`, s.ID).Scan(&nextTurnNo); err != nil {
		return fmt.Errorf("next turn_no: %w", err)
	}
	if err := insertTurnTx(ctx, tx, nextTurnNo, turn); err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit save turn: %w", err)
	}
	return nil
}

// CompleteSessionWithReport atomically marks the session COMPLETED (CAS on
// state_version) and persists the protobuf report payload.
func (r *Repo) CompleteSessionWithReport(ctx context.Context, expectedVersion int64, s domain.Session, report domain.Report) error {
	payload := report.Payload
	if len(payload) == 0 {
		var err error
		payload, err = r.codec.MarshalReport(report)
		if err != nil {
			return fmt.Errorf("marshal report payload: %w", err)
		}
	}
	recordPayload := report.RecordPayload
	if len(recordPayload) == 0 && report.Record != nil {
		var err error
		recordPayload, err = r.codec.MarshalReportRecord(*report.Record)
		if err != nil {
			return fmt.Errorf("marshal report record: %w", err)
		}
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE sessions
		SET status = $2,
		    overall_score = $3,
		    completed_at = $4,
		    current_question = NULL,
		    evidence_pending = $5,
		    state_version = $6,
		    evidence_next_at = $8,
		    state = ''::bytea
		WHERE id = $1 AND state_version = $7`,
		s.ID, int16(s.Status), s.OverallScore, s.CompletedAt,
		s.EvidencePending, s.StateVersion, expectedVersion, s.EvidenceNextAt,
	)
	if err != nil {
		return fmt.Errorf("complete session cas: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return casMissError(ctx, tx, s.ID)
	}

	createdAt := report.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO reports (session_id, payload, record_payload, created_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (session_id) DO UPDATE
		SET payload = EXCLUDED.payload,
		    record_payload = EXCLUDED.record_payload,
		    created_at = EXCLUDED.created_at`,
		report.SessionID, payload, recordPayload, createdAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("upsert report: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit complete session: %w", err)
	}
	return nil
}

// MarkEvidenceSynced clears evidence_pending for sessionID (idempotent).
func (r *Repo) MarkEvidenceSynced(ctx context.Context, sessionID string) error {
	tag, err := r.pool.Exec(ctx,
		`UPDATE sessions SET evidence_pending = FALSE WHERE id = $1 AND evidence_pending`, sessionID)
	if err != nil {
		return fmt.Errorf("mark evidence synced: %w", err)
	}
	return r.missOrNoop(ctx, tag.RowsAffected(), sessionID)
}

// MarkEvidenceRetry records a failed push attempt and schedules the next one.
// It is a no-op for sessions no longer pending or already abandoned.
func (r *Repo) MarkEvidenceRetry(ctx context.Context, sessionID string, attempts int, nextAt time.Time) error {
	tag, err := r.pool.Exec(ctx, `
		UPDATE sessions SET evidence_attempts = $2, evidence_next_at = $3
		WHERE id = $1 AND evidence_pending AND NOT evidence_failed`,
		sessionID, attempts, nextAt.UTC())
	if err != nil {
		return fmt.Errorf("mark evidence retry: %w", err)
	}
	return r.missOrNoop(ctx, tag.RowsAffected(), sessionID)
}

// MarkEvidenceFailed abandons the evidence push for sessionID.
// It is a no-op for sessions no longer pending or already abandoned.
func (r *Repo) MarkEvidenceFailed(ctx context.Context, sessionID string, attempts int) error {
	tag, err := r.pool.Exec(ctx, `
		UPDATE sessions SET evidence_attempts = $2, evidence_failed = TRUE
		WHERE id = $1 AND evidence_pending AND NOT evidence_failed`,
		sessionID, attempts)
	if err != nil {
		return fmt.Errorf("mark evidence failed: %w", err)
	}
	return r.missOrNoop(ctx, tag.RowsAffected(), sessionID)
}

// missOrNoop maps a guarded UPDATE that touched no rows to ErrSessionNotFound
// only when the session truly does not exist.
func (r *Repo) missOrNoop(ctx context.Context, affected int64, sessionID string) error {
	if affected > 0 {
		return nil
	}
	var exists bool
	if err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE id = $1)`, sessionID).Scan(&exists); err != nil {
		return fmt.Errorf("check session existence: %w", err)
	}
	if !exists {
		return domain.ErrSessionNotFound
	}
	return nil
}

// ClaimPendingEvidenceSessions leases up to limit due sessions in one statement
// (FOR UPDATE SKIP LOCKED) by pushing evidence_next_at to now+lease.
func (r *Repo) ClaimPendingEvidenceSessions(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]domain.Session, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.pool.Query(ctx, `
		UPDATE sessions SET evidence_next_at = $2
		WHERE id IN (
			SELECT id FROM sessions
			WHERE evidence_pending = TRUE
			  AND evidence_failed = FALSE
			  AND (evidence_next_at IS NULL OR evidence_next_at <= $1)
			ORDER BY started_at ASC, id ASC
			LIMIT $3
			FOR UPDATE SKIP LOCKED
		)
		RETURNING id, user_id, cv_id, jd_id, target_level, status,
		          state, state_version, schema_version, turn_count, max_turns, overall_score,
		          evidence_pending, evidence_attempts, evidence_next_at, evidence_failed,
		          current_question, skill_scores, out_of_kb_skills,
		          asked_card_ids, started_at, completed_at`,
		now.UTC(), now.UTC().Add(lease), limit)
	if err != nil {
		return nil, fmt.Errorf("claim pending evidence: %w", err)
	}
	defer rows.Close()

	var out []domain.Session
	for rows.Next() {
		s, err := r.scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.Before(out[j].StartedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// GetReport loads and decodes the persisted protobuf report (and optional ReportRecord) for sessionID.
func (r *Repo) GetReport(ctx context.Context, sessionID string) (domain.Report, error) {
	var (
		payload       []byte
		recordPayload []byte
		createdAt     time.Time
	)
	err := r.pool.QueryRow(ctx, `SELECT payload, record_payload, created_at FROM reports WHERE session_id = $1`, sessionID).
		Scan(&payload, &recordPayload, &createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Report{}, domain.ErrReportNotFound
	}
	if err != nil {
		return domain.Report{}, fmt.Errorf("get report: %w", err)
	}
	rep, err := r.codec.UnmarshalReport(payload)
	if err != nil {
		return domain.Report{}, fmt.Errorf("unmarshal report payload: %w", err)
	}
	if len(recordPayload) > 0 {
		rec, err := r.codec.UnmarshalReportRecord(recordPayload)
		if err != nil {
			return domain.Report{}, fmt.Errorf("unmarshal report record: %w", err)
		}
		rep.Record = &rec
		rep.RecordPayload = recordPayload
	}
	rep.CreatedAt = createdAt.UTC()
	return rep, nil
}

// ListSessions returns a keyset-paginated slice of sessions owned by userID.
func (r *Repo) ListSessions(ctx context.Context, userID string, filter application.ListSessionsFilter) (application.ListSessionsPage, error) {
	var total int32
	if filter.StatusFilter != nil {
		if err := r.pool.QueryRow(ctx, `SELECT COUNT(*) FROM sessions WHERE user_id = $1 AND status = $2`,
			userID, int16(*filter.StatusFilter)).Scan(&total); err != nil {
			return application.ListSessionsPage{}, fmt.Errorf("count sessions: %w", err)
		}
	} else {
		if err := r.pool.QueryRow(ctx, `SELECT COUNT(*) FROM sessions WHERE user_id = $1`, userID).Scan(&total); err != nil {
			return application.ListSessionsPage{}, fmt.Errorf("count sessions: %w", err)
		}
	}

	args := []any{userID}
	where := "WHERE user_id = $1"
	if filter.StatusFilter != nil {
		args = append(args, int16(*filter.StatusFilter))
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if filter.Cursor != nil {
		args = append(args, filter.Cursor.StartedAt.UTC(), filter.Cursor.ID)
		where += fmt.Sprintf(" AND (started_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	limit := filter.PageSize
	if limit <= 0 {
		limit = 20
	}
	args = append(args, limit+1)
	query := fmt.Sprintf(`
		SELECT id, user_id, cv_id, jd_id, target_level, status,
		       state_version, schema_version, turn_count, max_turns, overall_score,
		       evidence_pending, evidence_attempts, evidence_next_at, evidence_failed,
		       current_question, skill_scores, out_of_kb_skills,
		       asked_card_ids, started_at, completed_at
		FROM sessions
		%s
		ORDER BY started_at DESC, id DESC
		LIMIT $%d`, where, len(args))

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return application.ListSessionsPage{}, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()

	var sessions []domain.Session
	for rows.Next() {
		s, err := r.scanSessionSummary(rows)
		if err != nil {
			return application.ListSessionsPage{}, err
		}
		sessions = append(sessions, s)
	}
	if err := rows.Err(); err != nil {
		return application.ListSessionsPage{}, err
	}
	hasMore := int32(len(sessions)) > limit
	if hasMore {
		sessions = sessions[:limit]
	}
	return application.ListSessionsPage{
		Sessions:  sessions,
		HasMore:   hasMore,
		TotalSize: total,
	}, nil
}

// ListUserAskedCardIDs returns the deduplicated set of card IDs asked in all prior sessions of userID.
func (r *Repo) ListUserAskedCardIDs(ctx context.Context, userID string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT DISTINCT card_id
		FROM sessions, UNNEST(asked_card_ids) AS card_id
		WHERE user_id = $1
		ORDER BY card_id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list asked card ids: %w", err)
	}
	defer rows.Close()

	var cards []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		cards = append(cards, id)
	}
	return cards, rows.Err()
}

// PurgeUser records userID in purged_users and deletes all sessions (cascading
// turns and reports) for userID in a single transaction serialized against
// CreateSession via an advisory lock on userID.
func (r *Repo) PurgeUser(ctx context.Context, userID string) (int32, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, userID); err != nil {
		return 0, fmt.Errorf("lock user for purge: %w", err)
	}
	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `DELETE FROM purged_users WHERE purged_at <= $1`, now.Add(-purgedUserTTL)); err != nil {
		return 0, fmt.Errorf("prune expired purged users: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO purged_users (user_id, purged_at)
		VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET purged_at = EXCLUDED.purged_at`,
		userID, now,
	); err != nil {
		return 0, fmt.Errorf("record purged user: %w", err)
	}
	tag, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID)
	if err != nil {
		return 0, fmt.Errorf("purge user: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit purge user: %w", err)
	}
	return int32(tag.RowsAffected()), nil
}

// RecordReportAccess inserts an audit row in report_access_log.
func (r *Repo) RecordReportAccess(ctx context.Context, entry domain.ReportAccessLog) error {
	at := entry.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO report_access_log (admin_id, session_id, view, at)
		VALUES ($1, $2, $3, $4)`,
		entry.AdminID, entry.SessionID, entry.View.String(), at.UTC(),
	)
	if err != nil {
		return fmt.Errorf("record report access: %w", err)
	}
	return nil
}

// ListReportAccessLogs returns audit entries for sessionID (or all if sessionID is empty), newest first.
func (r *Repo) ListReportAccessLogs(ctx context.Context, sessionID string) ([]domain.ReportAccessLog, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if sessionID != "" {
		rows, err = r.pool.Query(ctx, `
			SELECT id, admin_id, session_id, view, at
			FROM report_access_log
			WHERE session_id = $1
			ORDER BY at DESC, id DESC`, sessionID)
	} else {
		rows, err = r.pool.Query(ctx, `
			SELECT id, admin_id, session_id, view, at
			FROM report_access_log
			ORDER BY at DESC, id DESC`)
	}
	if err != nil {
		return nil, fmt.Errorf("list report access logs: %w", err)
	}
	defer rows.Close()

	var out []domain.ReportAccessLog
	for rows.Next() {
		var (
			e       domain.ReportAccessLog
			viewStr string
		)
		if err := rows.Scan(&e.ID, &e.AdminID, &e.SessionID, &viewStr, &e.At); err != nil {
			return nil, fmt.Errorf("scan report access log: %w", err)
		}
		e.View = domain.ParseReportView(viewStr)
		e.At = e.At.UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func (r *Repo) scanSessionSummary(row scanner) (domain.Session, error) {
	return r.scanSessionRow(row, false)
}

func (r *Repo) scanSession(row scanner) (domain.Session, error) {
	return r.scanSessionRow(row, true)
}

func (r *Repo) scanSessionRow(row scanner, includeState bool) (domain.Session, error) {
	var (
		s           domain.Session
		targetLevel int16
		status      int16
		schemaVer   int32
		curQBytes   []byte
		scoresBytes []byte
		outKBBytes  []byte
		completedAt *time.Time
		evNextAt    *time.Time
	)
	var err error
	if includeState {
		err = row.Scan(
			&s.ID, &s.UserID, &s.CVID, &s.JDID, &targetLevel, &status,
			&s.State, &s.StateVersion, &schemaVer, &s.TurnCount, &s.MaxTurns, &s.OverallScore,
			&s.EvidencePending, &s.EvidenceAttempts, &evNextAt, &s.EvidenceFailed, &curQBytes, &scoresBytes, &outKBBytes,
			&s.AskedCardIDs, &s.StartedAt, &completedAt,
		)
	} else {
		err = row.Scan(
			&s.ID, &s.UserID, &s.CVID, &s.JDID, &targetLevel, &status,
			&s.StateVersion, &schemaVer, &s.TurnCount, &s.MaxTurns, &s.OverallScore,
			&s.EvidencePending, &s.EvidenceAttempts, &evNextAt, &s.EvidenceFailed, &curQBytes, &scoresBytes, &outKBBytes,
			&s.AskedCardIDs, &s.StartedAt, &completedAt,
		)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Session{}, domain.ErrSessionNotFound
	}
	if err != nil {
		return domain.Session{}, fmt.Errorf("scan session: %w", err)
	}
	if includeState {
		s.State, err = r.stateCipher.Decrypt(s.ID, s.State)
		if err != nil {
			return domain.Session{}, fmt.Errorf("decrypt session state: %w", err)
		}
	}
	s.TargetLevel = domain.SkillLevel(targetLevel)
	s.Status = domain.SessionStatus(status)
	s.SchemaVersion = uint32(schemaVer)
	s.StartedAt = s.StartedAt.UTC()
	if evNextAt != nil {
		t := evNextAt.UTC()
		s.EvidenceNextAt = &t
	}
	if completedAt != nil {
		t := completedAt.UTC()
		s.CompletedAt = &t
	}
	if len(curQBytes) > 0 {
		var q domain.QuestionPrompt
		if err := json.Unmarshal(curQBytes, &q); err != nil {
			return domain.Session{}, fmt.Errorf("unmarshal current_question: %w", err)
		}
		s.CurrentQuestion = &q
	}
	if len(scoresBytes) > 0 {
		if err := json.Unmarshal(scoresBytes, &s.SkillScores); err != nil {
			return domain.Session{}, fmt.Errorf("unmarshal skill_scores: %w", err)
		}
	}
	if len(outKBBytes) > 0 {
		if err := json.Unmarshal(outKBBytes, &s.OutOfKBSkills); err != nil {
			return domain.Session{}, fmt.Errorf("unmarshal out_of_kb_skills: %w", err)
		}
	}
	return s, nil
}

func insertTurnTx(ctx context.Context, tx pgx.Tx, turnNo int32, t domain.Turn) error {
	qBytes, err := marshalNullableJSON(t.Question)
	if err != nil {
		return fmt.Errorf("marshal turn question: %w", err)
	}
	gradingBytes, err := marshalNullableJSON(t.Grading)
	if err != nil {
		return fmt.Errorf("marshal turn grading: %w", err)
	}
	nextQBytes, err := marshalNullableJSON(t.NextQuestion)
	if err != nil {
		return fmt.Errorf("marshal turn next_question: %w", err)
	}
	scoresBytes, err := marshalSliceJSON(t.SkillScores)
	if err != nil {
		return fmt.Errorf("marshal turn skill_scores: %w", err)
	}
	var reqID *string
	if t.RequestID != "" {
		reqID = &t.RequestID
	}
	createdAt := t.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO turns (
			session_id, turn_no, request_id, question, answer_text,
			guard_verdict, guard_message, grading, next_question, skill_scores,
			session_status, is_completed, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		t.SessionID, turnNo, reqID, qBytes, t.AnswerText,
		int16(t.GuardVerdict), t.GuardMessage, gradingBytes, nextQBytes, scoresBytes,
		int16(t.SessionStatus), t.IsCompleted, createdAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("insert turn: %w", err)
	}
	return nil
}

func casMissError(ctx context.Context, tx pgx.Tx, sessionID string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE id = $1)`, sessionID).Scan(&exists); err != nil {
		return fmt.Errorf("check session existence: %w", err)
	}
	if !exists {
		return domain.ErrSessionNotFound
	}
	return domain.ErrStateConflict
}

func marshalNullableJSON(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	switch x := v.(type) {
	case *domain.QuestionPrompt:
		if x == nil {
			return nil, nil
		}
	case *domain.TurnGrading:
		if x == nil {
			return nil, nil
		}
	}
	return json.Marshal(v)
}

func marshalSliceJSON[T any](s []T) ([]byte, error) {
	if len(s) == 0 {
		return []byte("[]"), nil
	}
	return json.Marshal(s)
}
