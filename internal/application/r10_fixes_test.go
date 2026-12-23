package application_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/auth"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/codec"
	cvfake "github.com/NgMinPhuc/Interview-service/internal/infrastructure/cv/fake"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/memory"
)

const (
	testCVID   = "11111111-1111-4111-8111-111111111111"
	testJDID   = "22222222-2222-4222-8222-222222222222"
	testUserID = "33333333-3333-4333-8333-333333333333"
)

func TestConcurrentSubmitAndEndKeepsAnswerInReport(t *testing.T) {
	svc, repo, ai, _, _ := newTestService(t)
	ctx := userCtx(testUserID)

	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: testCVID, JDID: testJDID})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := startRes.Session.ID

	inAI := make(chan struct{})
	releaseAI := make(chan struct{})
	ai.conductTurnHook = func(ctx context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error) {
		close(inAI)
		<-releaseAI
		return ai.base.ConductTurn(ctx, req)
	}

	var submitErr error
	var submitRes application.SubmitAnswerResult
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		submitRes, submitErr = svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
			SessionID:  sessID,
			RequestID:  "req-b2",
			AnswerText: "Go channels synchronize goroutines safely.",
		})
	}()

	<-inAI

	var endErr error
	var endRep domain.Report
	wg.Add(1)
	go func() {
		defer wg.Done()
		endRep, endErr = svc.EndSession(ctx, application.EndSessionInput{
			SessionID: sessID,
			Reason:    "candidate_ended",
		})
	}()

	// Give EndSession time to block on the per-session lock before releasing AI.
	time.Sleep(25 * time.Millisecond)
	close(releaseAI)
	wg.Wait()

	if submitErr != nil {
		t.Fatalf("SubmitAnswer failed: %v", submitErr)
	}
	if endErr != nil {
		t.Fatalf("EndSession failed: %v", endErr)
	}
	if submitRes.Grading == nil {
		t.Fatalf("expected grading on submit")
	}
	sess, err := repo.GetSession(ctx, sessID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if !sess.IsCompleted() {
		t.Fatalf("expected COMPLETED session, got %v", sess.Status)
	}
	if sess.TurnCount != 1 {
		t.Fatalf("expected turn_count=1 (answer kept), got %d", sess.TurnCount)
	}
	if endRep.SessionID != sessID || endRep.Status != domain.SessionStatusCompleted {
		t.Fatalf("unexpected report: %+v", endRep)
	}
}

func TestThreeEqualRequestIDsCallAIOnce(t *testing.T) {
	svc, _, ai, _, _ := newTestService(t)
	ctx := userCtx(testUserID)

	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: testCVID, JDID: testJDID})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := startRes.Session.ID

	var started atomic.Int32
	releaseAI := make(chan struct{})
	ai.conductTurnHook = func(ctx context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error) {
		started.Add(1)
		<-releaseAI
		return ai.base.ConductTurn(ctx, req)
	}

	const n = 3
	results := make([]application.SubmitAnswerResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
				SessionID:  sessID,
				RequestID:  "req-dup",
				AnswerText: "Idempotent answer text for concurrency test.",
			})
		}(i)
	}

	time.Sleep(25 * time.Millisecond)
	close(releaseAI)
	wg.Wait()

	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d failed: %v", i, errs[i])
		}
	}
	if got := ai.turnCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 AI ConductTurn call, got %d", got)
	}
	for i := 1; i < n; i++ {
		if results[i].NextQuestion.QuestionID != results[0].NextQuestion.QuestionID {
			t.Fatalf("caller %d got different next question %q vs %q", i, results[i].NextQuestion.QuestionID, results[0].NextQuestion.QuestionID)
		}
	}
}

func TestTwoConcurrentEndsCallBuildReportOnce(t *testing.T) {
	svc, _, ai, _, _ := newTestService(t)
	ctx := userCtx(testUserID)

	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: testCVID, JDID: testJDID})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := startRes.Session.ID

	var buildCalls atomic.Int32
	releaseAI := make(chan struct{})
	ai.buildReportHook = func(ctx context.Context, req application.AIBuildReportReq) (application.AIBuildReportResp, error) {
		buildCalls.Add(1)
		<-releaseAI
		return ai.base.BuildReport(ctx, req)
	}

	reps := make([]domain.Report, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			reps[idx], errs[idx] = svc.EndSession(ctx, application.EndSessionInput{
				SessionID: sessID,
				Reason:    "done",
			})
		}(i)
	}

	time.Sleep(25 * time.Millisecond)
	close(releaseAI)
	wg.Wait()

	for i := 0; i < 2; i++ {
		if errs[i] != nil {
			t.Fatalf("EndSession %d failed: %v", i, errs[i])
		}
		if reps[i].SessionID != sessID {
			t.Fatalf("EndSession %d returned wrong session %q", i, reps[i].SessionID)
		}
	}
	if got := buildCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 BuildReport call, got %d", got)
	}
}

func TestCancelledWaiterDoesNotBlockOrLoseSubmit(t *testing.T) {
	svc, repo, ai, _, _ := newTestService(t)
	ctx := userCtx(testUserID)

	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: testCVID, JDID: testJDID})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := startRes.Session.ID

	inAI := make(chan struct{})
	releaseAI := make(chan struct{})
	ai.conductTurnHook = func(ctx context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error) {
		close(inAI)
		<-releaseAI
		return ai.base.ConductTurn(ctx, req)
	}

	var submitErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, submitErr = svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
			SessionID:  sessID,
			RequestID:  "req-running",
			AnswerText: "Running answer that must not be lost.",
		})
	}()

	<-inAI

	waitCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	_, waitErr := svc.EndSession(waitCtx, application.EndSessionInput{SessionID: sessID})
	if !errors.Is(waitErr, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded for timed-out waiter, got %v", waitErr)
	}

	close(releaseAI)
	wg.Wait()
	if submitErr != nil {
		t.Fatalf("running SubmitAnswer failed: %v", submitErr)
	}
	sess, err := repo.GetSession(ctx, sessID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if sess.TurnCount != 1 {
		t.Fatalf("expected turn_count=1, got %d", sess.TurnCount)
	}
}

func TestFinalTurnStoredButReportFailedRecoverableByGetSessionAndEnd(t *testing.T) {
	svc, _, ai, _, _ := newTestService(t)
	ctx := userCtx(testUserID)

	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: testCVID, JDID: testJDID})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := startRes.Session.ID

	// Turn 1 of 2 succeeds.
	if _, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-1",
		AnswerText: "First valid answer with enough detail.",
	}); err != nil {
		t.Fatalf("turn 1: %v", err)
	}

	// Turn 2 (final turn): BuildReport fails once.
	var failOnce atomic.Bool
	failOnce.Store(true)
	ai.buildReportHook = func(ctx context.Context, req application.AIBuildReportReq) (application.AIBuildReportResp, error) {
		if failOnce.Swap(false) {
			return application.AIBuildReportResp{}, domain.ErrAIUnavailable
		}
		return ai.base.BuildReport(ctx, req)
	}

	if _, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-2",
		AnswerText: "Second final valid answer with enough detail.",
	}); !errors.Is(err, domain.ErrAIUnavailable) {
		t.Fatalf("expected ErrAIUnavailable on failed auto-end, got %v", err)
	}

	// Recover via GetSession + EndSession (without needing the original request_id).
	sess, err := svc.GetSession(ctx, sessID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if !sess.IsActive() || sess.CurrentQuestion != nil {
		t.Fatalf("expected ACTIVE session with nil CurrentQuestion, got status=%v q=%v", sess.Status, sess.CurrentQuestion)
	}

	rep, err := svc.EndSession(ctx, application.EndSessionInput{SessionID: sessID})
	if err != nil {
		t.Fatalf("EndSession recovery failed: %v", err)
	}
	if rep.Status != domain.SessionStatusCompleted {
		t.Fatalf("expected COMPLETED report, got %v", rep.Status)
	}
}

func TestPurgeUserBlocksStartSession(t *testing.T) {
	svc, repo, _, _, _ := newTestService(t)
	candCtx := userCtx(testUserID)
	svcCtx := userCtx("99999999-9999-4999-8999-999999999999", domain.RoleService)

	// Purge before start -> StartSession refused with ErrUserPurged.
	if _, err := svc.PurgeUser(svcCtx, testUserID); err != nil {
		t.Fatalf("PurgeUser: %v", err)
	}
	if _, err := svc.StartSession(candCtx, application.StartSessionInput{CVID: testCVID, JDID: testJDID}); !errors.Is(err, domain.ErrUserPurged) {
		t.Fatalf("expected ErrUserPurged after purge, got %v", err)
	}

	// Concurrent PurgeUser vs StartSession on a fresh user never leaves an orphan session.
	const raceUser = "55555555-5555-4555-8555-555555555555"
	raceCtx := userCtx(raceUser)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = svc.StartSession(raceCtx, application.StartSessionInput{CVID: testCVID, JDID: testJDID})
	}()
	go func() {
		defer wg.Done()
		_, _ = svc.PurgeUser(svcCtx, raceUser)
	}()
	wg.Wait()

	page, err := repo.ListSessions(context.Background(), raceUser, application.ListSessionsFilter{PageSize: 10})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(page.Sessions) != 0 {
		t.Fatalf("expected 0 orphan sessions after concurrent purge/start, got %d", len(page.Sessions))
	}
}

func TestPurgeUserMarkExpiresAfterOneHour(t *testing.T) {
	svc, repo, _, _, clk := newTestService(t)
	repo.SetClock(clk.Now)
	candCtx := userCtx(testUserID)
	svcCtx := userCtx("99999999-9999-4999-8999-999999999999", domain.RoleService)

	if _, err := svc.PurgeUser(svcCtx, testUserID); err != nil {
		t.Fatalf("PurgeUser: %v", err)
	}
	// Still blocked within 1 hour.
	clk.t = clk.t.Add(59 * time.Minute)
	if _, err := svc.StartSession(candCtx, application.StartSessionInput{CVID: testCVID, JDID: testJDID}); !errors.Is(err, domain.ErrUserPurged) {
		t.Fatalf("expected ErrUserPurged before 1h expiry, got %v", err)
	}
	// Allowed once 1 hour has elapsed.
	clk.t = clk.t.Add(2 * time.Minute)
	if _, err := svc.StartSession(candCtx, application.StartSessionInput{CVID: testCVID, JDID: testJDID}); err != nil {
		t.Fatalf("expected StartSession to succeed after 1h purge mark expiry, got %v", err)
	}
}

func TestEvidenceRetryGetReportFailureCountsAttemptsAndStops(t *testing.T) {
	repo := memory.NewRepo()
	clk := &fixedClock{t: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	opt := application.DefaultOptions()
	opt.EvidenceMaxAttempts = 2
	opt.EvidenceBackoffBase = 10 * time.Second

	svc, err := application.NewService(application.Deps{
		Repo:          repo,
		AI:            &interceptAI{},
		CV:            &cvfake.Client{},
		ServiceTokens: auth.FakeServiceTokenProvider{},
		ReportCodec:   codec.ProtoReportCodec{},
		Clock:         clk,
		IDs:           &seqID{},
	}, opt)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Seed a session with evidence_pending=true but NO report in repo so GetReport fails.
	const missingRepSess = "66666666-6666-4666-8666-666666666666"
	s := domain.NewSession(missingRepSess, testUserID, domain.CandidateProfile{CVID: testCVID, JDID: testJDID}, []byte("s"), 1, nil, nil, nil, nil, clk.t)
	s.Status = domain.SessionStatusCompleted
	s.EvidencePending = true
	if err := repo.CreateSession(context.Background(), s, nil); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Attempt 1: GetReport fails -> attempts=1, not failed yet.
	svc.RetryPendingEvidence(context.Background())
	got, _ := repo.GetSession(context.Background(), missingRepSess)
	if got.EvidenceAttempts != 1 || got.EvidenceFailed {
		t.Fatalf("after attempt 1: attempts=%d failed=%v, want 1/false", got.EvidenceAttempts, got.EvidenceFailed)
	}

	// Advance past backoff -> Attempt 2 reaches EvidenceMaxAttempts=2 -> marked evidence_failed=true.
	clk.t = clk.t.Add(time.Minute)
	svc.RetryPendingEvidence(context.Background())
	got, _ = repo.GetSession(context.Background(), missingRepSess)
	if got.EvidenceAttempts != 2 || !got.EvidenceFailed {
		t.Fatalf("after attempt 2: attempts=%d failed=%v, want 2/true", got.EvidenceAttempts, got.EvidenceFailed)
	}
}
