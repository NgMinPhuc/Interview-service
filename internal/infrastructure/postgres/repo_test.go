package postgres_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/codec"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/postgres"
)

func openTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dbURL := os.Getenv("INTERVIEW_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("INTERVIEW_TEST_DATABASE_URL not set; skipping Postgres integration tests")
	}

	ctx := context.Background()
	schema := fmt.Sprintf("test_interview_%d", time.Now().UnixNano())

	adminPool, err := postgres.Open(ctx, dbURL, postgres.Options{MaxConns: 2})
	if err != nil {
		t.Fatalf("open admin pool: %v", err)
	}
	if _, err := adminPool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		adminPool.Close()
		t.Fatalf("create schema %s: %v", schema, err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
		adminPool.Close()
	})

	pool, err := postgres.Open(ctx, dbURL, postgres.Options{MaxConns: 4, SearchPath: schema})
	if err != nil {
		t.Fatalf("open schema pool: %v", err)
	}
	t.Cleanup(pool.Close)

	var out bytes.Buffer
	if err := postgres.Migrate(ctx, pool, "up", &out); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	// Verify down + up rollback works cleanly.
	if err := postgres.Migrate(ctx, pool, "down", &out); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if err := postgres.Migrate(ctx, pool, "up", &out); err != nil {
		t.Fatalf("migrate re-up: %v", err)
	}

	return pool
}

func openTestRepo(t *testing.T) *postgres.Repo {
	t.Helper()
	return postgres.NewRepo(openTestPool(t))
}

func TestPostgresRepoLifecycleCASPaginationAndPurge(t *testing.T) {
	repo := openTestRepo(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	// 1. CreateSession + GetSession.
	s1 := domain.NewSession(
		"sess-pg-1", "user-pg-1",
		domain.CandidateProfile{CVID: "cv-1", JDID: "jd-1", TargetLevel: domain.SkillLevelSenior},
		[]byte("state-v1"), 1,
		&domain.QuestionPrompt{QuestionID: "q-1", TurnIndex: 1, SkillID: "go", QuestionText: "Q1?", CardID: "card-a"},
		[]domain.SkillScoreSummary{{SkillID: "go", SkillName: "Go", Score: domain.SkillScore{Mean: 0.5, Alpha: 1, Beta: 1}}},
		[]domain.SkillRef{{SkillID: "rust", Name: "Rust"}},
		[]string{"card-a"},
		now,
	)
	initTurn := &domain.Turn{SessionID: s1.ID, Question: s1.CurrentQuestion, SessionStatus: domain.SessionStatusActive, CreatedAt: now}
	if err := repo.CreateSession(ctx, s1, initTurn); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	got, err := repo.GetSession(ctx, s1.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.StateVersion != 1 || string(got.State) != "state-v1" || got.CurrentQuestion.CardID != "card-a" {
		t.Fatalf("unexpected GetSession: %+v", got)
	}

	// 2. SaveTurnAndSession succeeds with expectedVersion=1, fails with ErrStateConflict on stale version=1.
	got.State = []byte("state-v2")
	got.StateVersion = 2
	got.TurnCount = 1
	got.AskedCardIDs = []string{"card-a", "card-b"}
	turn1 := domain.Turn{
		SessionID:     s1.ID,
		RequestID:     "req-pg-1",
		Question:      got.CurrentQuestion,
		AnswerText:    "My answer",
		GuardVerdict:  domain.GuardVerdictPass,
		Grading:       &domain.TurnGrading{TurnIndex: 1, SkillID: "go", GuardVerdict: domain.GuardVerdictPass},
		NextQuestion:  &domain.QuestionPrompt{QuestionID: "q-2", TurnIndex: 2, SkillID: "pg", QuestionText: "Q2?", CardID: "card-b"},
		SkillScores:   got.SkillScores,
		SessionStatus: domain.SessionStatusActive,
		CreatedAt:     now.Add(time.Second),
	}
	if err := repo.SaveTurnAndSession(ctx, 1, got, turn1); err != nil {
		t.Fatalf("SaveTurnAndSession: %v", err)
	}
	// Stale CAS version=1 must return ErrStateConflict.
	if err := repo.SaveTurnAndSession(ctx, 1, got, domain.Turn{SessionID: s1.ID, RequestID: "req-stale"}); !errors.Is(err, domain.ErrStateConflict) {
		t.Fatalf("expected ErrStateConflict on stale version, got %v", err)
	}

	// 3. GetTurnByRequestID returns stored turn.
	foundTurn, ok, err := repo.GetTurnByRequestID(ctx, s1.ID, "req-pg-1")
	if err != nil || !ok || foundTurn.AnswerText != "My answer" || foundTurn.NextQuestion.QuestionID != "q-2" {
		t.Fatalf("GetTurnByRequestID failed: ok=%v err=%v turn=%+v", ok, err, foundTurn)
	}

	// 4. ListUserAskedCardIDs.
	asked, err := repo.ListUserAskedCardIDs(ctx, "user-pg-1")
	if err != nil || len(asked) != 2 {
		t.Fatalf("ListUserAskedCardIDs failed: %v %v", asked, err)
	}

	// 5. CompleteSessionWithReport + GetReport + PendingEvidence + MarkEvidenceSynced.
	completedAt := now.Add(2 * time.Minute)
	rep := domain.Report{
		SessionID:    s1.ID,
		Status:       domain.SessionStatusCompleted,
		TargetLevel:  domain.SkillLevelSenior,
		OverallScore: 0.82,
		Skills: []domain.SkillReport{
			{SkillID: "go", SkillName: "Go", Score: domain.SkillScore{Mean: 0.82, Alpha: 4, Beta: 1}, TurnsAsked: 1},
		},
		StartedAt:   now,
		CompletedAt: completedAt,
		CreatedAt:   completedAt,
	}
	rep.Payload, err = (codec.ProtoReportCodec{}).MarshalReport(rep)
	if err != nil {
		t.Fatalf("MarshalReport: %v", err)
	}
	got.Status = domain.SessionStatusCompleted
	got.OverallScore = rep.OverallScore
	got.CompletedAt = &completedAt
	got.CurrentQuestion = nil
	got.EvidencePending = true
	got.StateVersion = 3

	if err := repo.CompleteSessionWithReport(ctx, 2, got, rep); err != nil {
		t.Fatalf("CompleteSessionWithReport: %v", err)
	}
	loadedRep, err := repo.GetReport(ctx, s1.ID)
	if err != nil || loadedRep.OverallScore != 0.82 || len(loadedRep.Skills) != 1 {
		t.Fatalf("GetReport failed: %+v %v", loadedRep, err)
	}

	pending, err := repo.ClaimPendingEvidenceSessions(ctx, time.Now().UTC(), 0, 10)
	if err != nil || len(pending) != 1 || pending[0].ID != s1.ID {
		t.Fatalf("ListPendingEvidenceSessions failed: %+v %v", pending, err)
	}
	if err := repo.MarkEvidenceSynced(ctx, s1.ID); err != nil {
		t.Fatalf("MarkEvidenceSynced: %v", err)
	}
	pending, _ = repo.ClaimPendingEvidenceSessions(ctx, time.Now().UTC(), 0, 10)
	if len(pending) != 0 {
		t.Fatalf("expected 0 pending evidence sessions, got %d", len(pending))
	}

	// 6. ListSessions keyset pagination + status filter + cross-session request_id isolation.
	s2 := domain.NewSession("sess-pg-2", "user-pg-1", domain.CandidateProfile{CVID: "cv-1", JDID: "jd-1"}, []byte("s"), 1, nil, nil, nil, nil, now.Add(5*time.Minute))
	if err := repo.CreateSession(ctx, s2, nil); err != nil {
		t.Fatalf("CreateSession s2: %v", err)
	}
	// Using the same request_id ("req-pg-1") in a different session must succeed (session-scoped unique index).
	s2.StateVersion = 2
	if err := repo.SaveTurnAndSession(ctx, 1, s2, domain.Turn{
		SessionID:     s2.ID,
		RequestID:     "req-pg-1",
		AnswerText:    "Independent session turn",
		GuardVerdict:  domain.GuardVerdictPass,
		SessionStatus: domain.SessionStatusActive,
		CreatedAt:     now.Add(6 * time.Minute),
	}); err != nil {
		t.Fatalf("same request_id in different session should succeed, got %v", err)
	}
	page1, err := repo.ListSessions(ctx, "user-pg-1", application.ListSessionsFilter{PageSize: 1})
	if err != nil || len(page1.Sessions) != 1 || !page1.HasMore || page1.TotalSize != 2 || page1.Sessions[0].ID != "sess-pg-2" {
		t.Fatalf("ListSessions page1 unexpected: %+v %v", page1, err)
	}
	page2, err := repo.ListSessions(ctx, "user-pg-1", application.ListSessionsFilter{
		PageSize: 1,
		Cursor:   &application.SessionCursor{StartedAt: page1.Sessions[0].StartedAt, ID: page1.Sessions[0].ID},
	})
	if err != nil || len(page2.Sessions) != 1 || page2.HasMore || page2.Sessions[0].ID != "sess-pg-1" {
		t.Fatalf("ListSessions page2 unexpected: %+v %v", page2, err)
	}

	// 7. PurgeUser cascades turns & reports and returns deleted count.
	deleted, err := repo.PurgeUser(ctx, "user-pg-1")
	if err != nil || deleted != 2 {
		t.Fatalf("PurgeUser failed: deleted=%d err=%v", deleted, err)
	}
	if _, err := repo.GetReport(ctx, s1.ID); !errors.Is(err, domain.ErrReportNotFound) {
		t.Fatalf("expected report cascaded on PurgeUser, got %v", err)
	}
}

func TestPostgresEvidenceRetryColumns(t *testing.T) {
	repo := openTestRepo(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	mk := func(id string, started time.Time) {
		s := domain.NewSession(id, "user-ev", domain.CandidateProfile{CVID: "cv", JDID: "jd"}, []byte("s"), 1, nil, nil, nil, nil, started)
		if err := repo.CreateSession(ctx, s, nil); err != nil {
			t.Fatalf("CreateSession %s: %v", id, err)
		}
		s.Status = domain.SessionStatusCompleted
		s.EvidencePending = true
		s.StateVersion = 2
		if err := repo.CompleteSessionWithReport(ctx, 1, s, domain.Report{SessionID: id, CreatedAt: started}); err != nil {
			t.Fatalf("Complete %s: %v", id, err)
		}
	}
	mk("ev-a", now.Add(-3*time.Hour))
	mk("ev-b", now.Add(-2*time.Hour))
	mk("ev-c", now.Add(-1*time.Hour))

	ids := func(at time.Time) []string {
		got, err := repo.ClaimPendingEvidenceSessions(ctx, at, 0, 10)
		if err != nil {
			t.Fatalf("ClaimPendingEvidenceSessions: %v", err)
		}
		out := make([]string, 0, len(got))
		for _, s := range got {
			out = append(out, s.ID)
		}
		return out
	}
	if got := ids(now); len(got) != 3 {
		t.Fatalf("all three should be due, got %v", got)
	}

	next := now.Add(10 * time.Minute)
	if err := repo.MarkEvidenceRetry(ctx, "ev-a", 2, next); err != nil {
		t.Fatalf("MarkEvidenceRetry: %v", err)
	}
	if err := repo.MarkEvidenceFailed(ctx, "ev-b", 1); err != nil {
		t.Fatalf("MarkEvidenceFailed: %v", err)
	}

	if got := ids(now); len(got) != 1 || got[0] != "ev-c" {
		t.Fatalf("a is backing off and b failed; want [ev-c], got %v", got)
	}
	if got := ids(next); len(got) != 2 || got[0] != "ev-a" || got[1] != "ev-c" {
		t.Fatalf("at next_at a is due again; want [ev-a ev-c], got %v", got)
	}

	a, err := repo.GetSession(ctx, "ev-a")
	if err != nil || a.EvidenceAttempts != 2 || a.EvidenceNextAt == nil || !a.EvidenceNextAt.Equal(next) || a.EvidenceFailed {
		t.Fatalf("unexpected session a: %+v err=%v", a, err)
	}
	b, err := repo.GetSession(ctx, "ev-b")
	if err != nil || b.EvidenceAttempts != 1 || !b.EvidenceFailed || !b.EvidencePending {
		t.Fatalf("unexpected session b: %+v err=%v", b, err)
	}

	// Lease: a claim hides the rows from other claimers until the lease expires.
	lease := func(at time.Time) []string {
		got, err := repo.ClaimPendingEvidenceSessions(ctx, at, time.Minute, 10)
		if err != nil {
			t.Fatalf("claim with lease: %v", err)
		}
		out := make([]string, 0, len(got))
		for _, s := range got {
			out = append(out, s.ID)
		}
		return out
	}
	if got := lease(next); len(got) != 2 {
		t.Fatalf("first claim should lease a and c, got %v", got)
	}
	if got := lease(next); len(got) != 0 {
		t.Fatalf("leased rows must not be claimed twice, got %v", got)
	}
	if got := lease(next.Add(2 * time.Minute)); len(got) != 2 {
		t.Fatalf("expired lease should be claimable again, got %v", got)
	}

	// Guards: synced rows and abandoned rows ignore later retry/failed writes.
	if err := repo.MarkEvidenceSynced(ctx, "ev-c"); err != nil {
		t.Fatalf("MarkEvidenceSynced: %v", err)
	}
	if err := repo.MarkEvidenceFailed(ctx, "ev-c", 5); err != nil {
		t.Fatalf("MarkEvidenceFailed on synced: %v", err)
	}
	if c, _ := repo.GetSession(ctx, "ev-c"); c.EvidenceFailed || c.EvidenceAttempts != 0 {
		t.Fatalf("synced session must not be marked failed: %+v", c)
	}
	if err := repo.MarkEvidenceRetry(ctx, "ev-b", 7, next); err != nil {
		t.Fatalf("MarkEvidenceRetry on failed: %v", err)
	}
	if b, _ := repo.GetSession(ctx, "ev-b"); b.EvidenceAttempts != 1 || (b.EvidenceNextAt != nil && b.EvidenceNextAt.Equal(next)) {
		t.Fatalf("failed session must ignore retry writes: %+v", b)
	}

	if err := repo.MarkEvidenceRetry(ctx, "missing", 1, next); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Fatalf("want ErrSessionNotFound, got %v", err)
	}
	if err := repo.MarkEvidenceFailed(ctx, "missing", 1); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Fatalf("want ErrSessionNotFound, got %v", err)
	}
}

// Starting a session while the account is being purged must never leave a
// session behind, whichever transaction gets the lock first.
func TestPostgresPurgeRacingCreateSessionLeavesNoOrphan(t *testing.T) {
	repo := openTestRepo(t)
	ctx := context.Background()

	for i := 0; i < 20; i++ {
		userID := fmt.Sprintf("user-race-%d", i)
		sess := domain.NewSession(
			fmt.Sprintf("sess-race-%d", i), userID,
			domain.CandidateProfile{CVID: "cv", JDID: "jd", TargetLevel: domain.SkillLevelMid},
			[]byte("state"), 1,
			&domain.QuestionPrompt{QuestionID: "q", TurnIndex: 1, SkillID: "go", QuestionText: "Q?", CardID: "card"},
			nil, nil, []string{"card"}, time.Now().UTC(),
		)
		turn := &domain.Turn{SessionID: sess.ID, Question: sess.CurrentQuestion, SessionStatus: domain.SessionStatusActive, CreatedAt: time.Now().UTC()}

		start := make(chan struct{})
		createErr := make(chan error, 1)
		purgeErr := make(chan error, 1)
		go func() { <-start; createErr <- repo.CreateSession(ctx, sess, turn) }()
		go func() { <-start; _, err := repo.PurgeUser(ctx, userID); purgeErr <- err }()
		close(start)

		if err := <-createErr; err != nil && !errors.Is(err, domain.ErrUserPurged) {
			t.Fatalf("CreateSession: %v", err)
		}
		if err := <-purgeErr; err != nil {
			t.Fatalf("PurgeUser: %v", err)
		}
		if _, err := repo.GetSession(ctx, sess.ID); !errors.Is(err, domain.ErrSessionNotFound) {
			t.Fatalf("iteration %d: session survived the purge: %v", i, err)
		}
		// The mark still blocks a late start.
		if err := repo.CreateSession(ctx, sess, turn); !errors.Is(err, domain.ErrUserPurged) {
			t.Fatalf("iteration %d: late CreateSession = %v, want ErrUserPurged", i, err)
		}
	}
}

func TestPostgresStateEncryptionAndCompletionClear(t *testing.T) {
	pool := openTestPool(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	cipher1, err := postgres.NewStateCipher(testKey(0x55))
	if err != nil {
		t.Fatalf("NewStateCipher 1: %v", err)
	}
	cipher2, err := postgres.NewStateCipher(testKey(0x66))
	if err != nil {
		t.Fatalf("NewStateCipher 2: %v", err)
	}

	encRepo := postgres.NewRepo(pool, postgres.WithStateCipher(cipher1))
	plainRepo := postgres.NewRepo(pool)
	wrongKeyRepo := postgres.NewRepo(pool, postgres.WithStateCipher(cipher2))

	// 1. Encrypted write stores ciphertext in DB and decrypts on read.
	plainState := []byte("synthetic-cv-passage-state-v1")
	s := domain.NewSession("sess-enc-1", "user-enc-1", domain.CandidateProfile{CVID: "cv", JDID: "jd"}, plainState, 1, nil, nil, nil, nil, now)
	if err := encRepo.CreateSession(ctx, s, nil); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	var rawState []byte
	if err := pool.QueryRow(ctx, `SELECT state FROM sessions WHERE id = $1`, s.ID).Scan(&rawState); err != nil {
		t.Fatalf("select raw state: %v", err)
	}
	if bytes.Contains(rawState, plainState) {
		t.Fatalf("raw DB state must be encrypted, not plaintext")
	}

	got, err := encRepo.GetSession(ctx, s.ID)
	if err != nil {
		t.Fatalf("GetSession with key: %v", err)
	}
	if !bytes.Equal(got.State, plainState) {
		t.Fatalf("decrypted state mismatch: got %q, want %q", got.State, plainState)
	}

	// Reading encrypted row without a key or with wrong key must fail on GetSession,
	// but ListSessions only reads summary columns and must still succeed.
	if _, err := plainRepo.GetSession(ctx, s.ID); err == nil {
		t.Fatalf("expected error reading encrypted session without key")
	}
	if _, err := wrongKeyRepo.GetSession(ctx, s.ID); err == nil {
		t.Fatalf("expected error reading encrypted session with wrong key")
	}
	if page, err := wrongKeyRepo.ListSessions(ctx, s.UserID, application.ListSessionsFilter{PageSize: 10}); err != nil || len(page.Sessions) != 1 || page.Sessions[0].ID != s.ID {
		t.Fatalf("ListSessions with wrong key should succeed on summary columns: page=%+v err=%v", page, err)
	}
	if page, err := plainRepo.ListSessions(ctx, s.UserID, application.ListSessionsFilter{PageSize: 10}); err != nil || len(page.Sessions) != 1 || page.Sessions[0].ID != s.ID {
		t.Fatalf("ListSessions without key should succeed on summary columns: page=%+v err=%v", page, err)
	}

	// 2. Completing the session clears state to 0 bytes in the same transaction.
	completedAt := now.Add(time.Minute)
	got.Status = domain.SessionStatusCompleted
	got.CompletedAt = &completedAt
	got.EvidencePending = true
	got.StateVersion = 2
	if err := encRepo.CompleteSessionWithReport(ctx, 1, got, domain.Report{SessionID: s.ID, CreatedAt: completedAt}); err != nil {
		t.Fatalf("CompleteSessionWithReport: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT state FROM sessions WHERE id = $1`, s.ID).Scan(&rawState); err != nil {
		t.Fatalf("select cleared state: %v", err)
	}
	if len(rawState) != 0 {
		t.Fatalf("expected 0-byte state after completion, got %d bytes", len(rawState))
	}
	// Reading a completed session with empty state works for both encrypted and plain repos.
	gotAfter, err := encRepo.GetSession(ctx, s.ID)
	if err != nil || len(gotAfter.State) != 0 {
		t.Fatalf("GetSession after completion: state=%x err=%v", gotAfter.State, err)
	}
	if pending, err := encRepo.ClaimPendingEvidenceSessions(ctx, completedAt, 0, 10); err != nil || len(pending) != 1 || len(pending[0].State) != 0 {
		t.Fatalf("ClaimPendingEvidenceSessions after completion: pending=%+v err=%v", pending, err)
	}

	// 3. Legacy unencrypted row is still readable by the encrypted repo.
	legacyState := []byte("legacy-plain-state-before-encryption")
	legacySess := domain.NewSession("sess-enc-legacy", "user-enc-1", domain.CandidateProfile{CVID: "cv", JDID: "jd"}, legacyState, 1, nil, nil, nil, nil, now.Add(2*time.Minute))
	if err := plainRepo.CreateSession(ctx, legacySess, nil); err != nil {
		t.Fatalf("CreateSession legacy: %v", err)
	}
	gotLegacy, err := encRepo.GetSession(ctx, legacySess.ID)
	if err != nil {
		t.Fatalf("GetSession legacy with encrypted repo: %v", err)
	}
	if !bytes.Equal(gotLegacy.State, legacyState) {
		t.Fatalf("legacy state mismatch: got %q, want %q", gotLegacy.State, legacyState)
	}
}
