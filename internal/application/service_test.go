package application_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
	aifake "github.com/NgMinPhuc/Interview-service/internal/infrastructure/ai/fake"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/auth"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/codec"
	cvfake "github.com/NgMinPhuc/Interview-service/internal/infrastructure/cv/fake"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/memory"
)

type fixedClock struct{ t time.Time }

func (c *fixedClock) Now() time.Time { return c.t }

type seqID struct{ n atomic.Int64 }

func (s *seqID) NewID() string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", s.n.Add(1)) }

type interceptAI struct {
	base            application.AIClient
	initCalls       atomic.Int32
	turnCalls       atomic.Int32
	lastPrevCards   []string
	lastMaxTurns    int32
	conductTurnHook func(ctx context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error)
	buildReportHook func(ctx context.Context, req application.AIBuildReportReq) (application.AIBuildReportResp, error)
}

func (i *interceptAI) InitSession(ctx context.Context, req application.AIInitSessionReq) (application.AIInitSessionResp, error) {
	i.initCalls.Add(1)
	i.lastPrevCards = append([]string{}, req.PreviouslyAskedCardIDs...)
	i.lastMaxTurns = req.MaxTurns
	return i.base.InitSession(ctx, req)
}

func (i *interceptAI) ConductTurn(ctx context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error) {
	i.turnCalls.Add(1)
	if i.conductTurnHook != nil {
		return i.conductTurnHook(ctx, req)
	}
	return i.base.ConductTurn(ctx, req)
}

func (i *interceptAI) BuildReport(ctx context.Context, req application.AIBuildReportReq) (application.AIBuildReportResp, error) {
	if i.buildReportHook != nil {
		return i.buildReportHook(ctx, req)
	}
	return i.base.BuildReport(ctx, req)
}

const serviceToken = "dev:interview-service:SERVICE"

func userCtx(userID string, roles ...domain.Role) context.Context {
	if len(roles) == 0 {
		roles = []domain.Role{domain.RoleCandidate}
	}
	return application.WithPrincipal(context.Background(), application.Principal{
		UserID:   userID,
		Roles:    roles,
		RawToken: "jwt-" + userID,
	})
}

func newTestService(t *testing.T) (*application.Service, *memory.Repo, *interceptAI, *cvfake.Client, *fixedClock) {
	t.Helper()
	repo := memory.NewRepo()
	ai := &interceptAI{base: &aifake.Client{MaxTurns: 2}}
	cv := &cvfake.Client{}
	clk := &fixedClock{t: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	opt := application.DefaultOptions()
	opt.TurnTimeout = 200 * time.Millisecond

	svc, err := application.NewService(application.Deps{
		Repo:          repo,
		AI:            ai,
		CV:            cv,
		ServiceTokens: auth.FakeServiceTokenProvider{},
		ReportCodec:   codec.ProtoReportCodec{},
		Clock:         clk,
		IDs:           &seqID{},
	}, opt)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, repo, ai, cv, clk
}

func TestStartSubmitIdempotencyGuardBlockAndAutoEnd(t *testing.T) {
	svc, repo, ai, cv, _ := newTestService(t)
	ctx := userCtx("33333333-3333-4333-8333-333333333333")

	// Start session 1.
	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := startRes.Session.ID
	if startRes.Session.Status != domain.SessionStatusActive || startRes.Session.CurrentQuestion == nil {
		t.Fatalf("expected active session with first question")
	}

	// Guard block: answer too short -> turn stored, turn_count NOT incremented.
	guardRes, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-guard",
		AnswerText: "ok",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer guard: %v", err)
	}
	if guardRes.GuardVerdict != domain.GuardVerdictTooShort {
		t.Fatalf("expected TOO_SHORT, got %v", guardRes.GuardVerdict)
	}
	sAfterGuard, _ := repo.GetSession(ctx, sessID)
	if sAfterGuard.TurnCount != 0 {
		t.Fatalf("guard block must not increment turn_count, got %d", sAfterGuard.TurnCount)
	}

	// Turn 1 valid answer.
	res1, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-1",
		AnswerText: "Go multiplexes goroutines (G) onto OS threads (M) via logical processors (P) with work stealing.",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer #1: %v", err)
	}
	if res1.GuardVerdict != domain.GuardVerdictPass || res1.IsCompleted {
		t.Fatalf("unexpected turn 1 result: %+v", res1)
	}
	callsBeforeRetry := ai.turnCalls.Load()

	// Idempotent retry with same request_id -> returns stored result without calling AI again.
	res1Retry, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-1",
		AnswerText: "Go multiplexes goroutines (G) onto OS threads (M) via logical processors (P) with work stealing.",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer #1 retry: %v", err)
	}
	if ai.turnCalls.Load() != callsBeforeRetry {
		t.Fatalf("idempotent retry must not re-invoke AI")
	}
	if res1Retry.NextQuestion == nil || res1Retry.NextQuestion.QuestionID != res1.NextQuestion.QuestionID {
		t.Fatalf("idempotent retry returned different result: %+v vs %+v", res1Retry, res1)
	}

	// Report not ready while active.
	if _, err := svc.GetReport(ctx, sessID); !errors.Is(err, domain.ErrReportNotReady) {
		t.Fatalf("expected ErrReportNotReady, got %v", err)
	}

	// Turn 2 (max_turns=2) -> session_finished triggers automatic EndSession + CV PushSessionEvidence.
	res2, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-2",
		AnswerText: "GIN indexes JSONB/arrays/full-text while B-Tree handles equality and range scans.",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer #2: %v", err)
	}
	if !res2.IsCompleted || res2.Status != domain.SessionStatusCompleted {
		t.Fatalf("expected session auto-completed, got %+v", res2)
	}
	if cv.PushedCount() != 1 {
		t.Fatalf("expected 1 PushSessionEvidence call, got %d", cv.PushedCount())
	}
	if len(cv.PushedTokens) != 1 || cv.PushedTokens[0] != serviceToken {
		t.Fatalf("auto-End must push with the service token, got %v", cv.PushedTokens)
	}

	// Report is now available (projected to USER view).
	rep, err := svc.GetReport(ctx, sessID)
	if err != nil {
		t.Fatalf("GetReport: %v", err)
	}
	if rep.SessionID != sessID || len(rep.Skills) == 0 || rep.Disclaimer == "" {
		t.Fatalf("unexpected report: %+v", rep)
	}
	storedRep, err := repo.GetReport(ctx, sessID)
	if err != nil || len(storedRep.Payload) == 0 {
		t.Fatalf("expected persisted report payload, err=%v len=%d", err, len(storedRep.Payload))
	}

	// Second session for same user passes previously asked card IDs to AI InitSession.
	if _, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"}); err != nil {
		t.Fatalf("StartSession #2: %v", err)
	}
	if len(ai.lastPrevCards) == 0 {
		t.Fatalf("expected previously asked card IDs passed to AI InitSession")
	}
}

func TestSubmitAnswerAITimeoutPreservesState(t *testing.T) {
	svc, repo, ai, _, _ := newTestService(t)
	ctx := userCtx("33333333-3333-4333-8333-333333333333")

	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	before, _ := repo.GetSession(ctx, startRes.Session.ID)

	ai.conductTurnHook = func(_ context.Context, _ application.AIConductTurnReq) (application.AIConductTurnResp, error) {
		return application.AIConductTurnResp{}, domain.ErrAITimeout
	}

	_, err = svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  startRes.Session.ID,
		RequestID:  "req-timeout",
		AnswerText: "Detailed answer that triggers AI timeout.",
	})
	if !errors.Is(err, domain.ErrAITimeout) {
		t.Fatalf("expected ErrAITimeout, got %v", err)
	}

	after, _ := repo.GetSession(ctx, startRes.Session.ID)
	if after.StateVersion != before.StateVersion || after.TurnCount != before.TurnCount {
		t.Fatalf("AI timeout mutated session state: before=%+v after=%+v", before, after)
	}
}

func TestSubmitAnswerResubmitAfterAITimeout(t *testing.T) {
	for _, tc := range []struct {
		name     string
		retryReq string
	}{
		{name: "same_request_id", retryReq: "req-timeout-1"},
		{name: "new_request_id", retryReq: "req-retry-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo, ai, _, _ := newTestService(t)
			ctx := userCtx("33333333-3333-4333-8333-333333333333")

			startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
			if err != nil {
				t.Fatalf("StartSession: %v", err)
			}

			ai.conductTurnHook = func(_ context.Context, _ application.AIConductTurnReq) (application.AIConductTurnResp, error) {
				return application.AIConductTurnResp{}, domain.ErrAITimeout
			}

			_, err = svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
				SessionID:  startRes.Session.ID,
				RequestID:  "req-timeout-1",
				AnswerText: "Detailed answer that initially times out.",
			})
			if !errors.Is(err, domain.ErrAITimeout) {
				t.Fatalf("expected ErrAITimeout, got %v", err)
			}

			// Verify no half-written turn was stored for the timed-out request.
			if _, found, err := repo.GetTurnByRequestID(ctx, startRes.Session.ID, "req-timeout-1"); err != nil {
				t.Fatalf("GetTurnByRequestID: %v", err)
			} else if found {
				t.Fatalf("expected no stored turn after AI timeout")
			}

			// Clear the timeout hook and resubmit the same question.
			ai.conductTurnHook = nil
			res, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
				SessionID:  startRes.Session.ID,
				RequestID:  tc.retryReq,
				AnswerText: "Detailed answer on retry.",
			})
			if err != nil {
				t.Fatalf("resubmit after AI timeout failed: %v", err)
			}
			if res.SessionID != startRes.Session.ID {
				t.Fatalf("unexpected session id %q", res.SessionID)
			}

			after, err := repo.GetSession(ctx, startRes.Session.ID)
			if err != nil {
				t.Fatalf("GetSession: %v", err)
			}
			if after.TurnCount != 1 {
				t.Fatalf("expected TurnCount=1 after retry, got %d", after.TurnCount)
			}
		})
	}
}

func TestSubmitAnswerCASConflict(t *testing.T) {
	svc, repo, ai, _, _ := newTestService(t)
	ctx := userCtx("33333333-3333-4333-8333-333333333333")

	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := startRes.Session.ID

	// Simulate concurrent writer bumping state_version while AI ConductTurn is in flight.
	ai.conductTurnHook = func(c context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error) {
		cur, _ := repo.GetSession(c, sessID)
		cur.StateVersion++
		_ = repo.SaveTurnAndSession(c, 1, cur, domain.Turn{SessionID: sessID, RequestID: "concurrent"})
		return ai.base.ConductTurn(c, req)
	}

	_, err = svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-cas",
		AnswerText: "Valid answer hitting CAS conflict.",
	})
	if !errors.Is(err, domain.ErrStateConflict) {
		t.Fatalf("expected ErrStateConflict, got %v", err)
	}
}

func TestEndSessionEvidencePendingAndRetryWorker(t *testing.T) {
	svc, repo, _, cv, clk := newTestService(t)
	ctx := userCtx("33333333-3333-4333-8333-333333333333")

	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := startRes.Session.ID

	// Inject CV failure on EndSession.
	cv.PushErr = domain.ErrCVUnavailable
	if _, err := svc.EndSession(ctx, application.EndSessionInput{SessionID: sessID, Reason: "done"}); err != nil {
		t.Fatalf("EndSession should still succeed when CV push fails: %v", err)
	}
	sess, _ := repo.GetSession(ctx, sessID)
	if !sess.EvidencePending {
		t.Fatalf("expected evidence_pending=true after CV failure")
	}

	// Clear CV failure and run background retry worker once.
	cv.PushErr = nil
	clk.t = clk.t.Add(time.Hour) // past the retry backoff
	synced := svc.RetryPendingEvidence(context.Background())
	if synced != 1 {
		t.Fatalf("expected 1 synced session, got %d", synced)
	}
	sess, _ = repo.GetSession(ctx, sessID)
	if sess.EvidencePending {
		t.Fatalf("expected evidence_pending=false after retry")
	}
	if len(cv.PushedTokens) != 1 || cv.PushedTokens[0] != "dev:interview-service:SERVICE" {
		t.Fatalf("expected service token forwarded on retry, got %v", cv.PushedTokens)
	}
}

func TestListSessionsPaginationAndPurgeUserRBAC(t *testing.T) {
	svc, _, _, _, clk := newTestService(t)
	ctx := userCtx("33333333-3333-4333-8333-333333333333")

	for i := 0; i < 3; i++ {
		clk.t = clk.t.Add(time.Minute)
		if _, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"}); err != nil {
			t.Fatalf("StartSession %d: %v", i, err)
		}
	}

	page1, err := svc.ListSessions(ctx, application.ListSessionsInput{PageSize: 2})
	if err != nil {
		t.Fatalf("ListSessions page 1: %v", err)
	}
	if len(page1.Sessions) != 2 || page1.NextPageToken == "" || page1.TotalSize != 3 {
		t.Fatalf("unexpected page 1: %+v", page1)
	}
	page2, err := svc.ListSessions(ctx, application.ListSessionsInput{PageSize: 2, PageToken: page1.NextPageToken})
	if err != nil {
		t.Fatalf("ListSessions page 2: %v", err)
	}
	if len(page2.Sessions) != 1 || page2.NextPageToken != "" {
		t.Fatalf("unexpected page 2: %+v", page2)
	}

	// Candidate cannot call PurgeUser.
	if _, err := svc.PurgeUser(ctx, "33333333-3333-4333-8333-333333333333"); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for candidate PurgeUser, got %v", err)
	}

	// SERVICE role can call PurgeUser (and second call is idempotent returning 0).
	svcCtx := userCtx("identity-service", domain.RoleService)
	res, err := svc.PurgeUser(svcCtx, "33333333-3333-4333-8333-333333333333")
	if err != nil || res.DeletedSessions != 3 {
		t.Fatalf("PurgeUser failed: %+v %v", res, err)
	}
	res2, err := svc.PurgeUser(svcCtx, "33333333-3333-4333-8333-333333333333")
	if err != nil || res2.DeletedSessions != 0 {
		t.Fatalf("idempotent PurgeUser failed: %+v %v", res2, err)
	}
}

func TestSubmitAnswerAutoEndFailureRecoversOnIdempotentRetry(t *testing.T) {
	svc, repo, ai, cv, _ := newTestService(t)
	ctx := userCtx("33333333-3333-4333-8333-333333333333")

	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sid := startRes.Session.ID

	// Turn 1 succeeds normally.
	if _, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sid,
		RequestID:  "req-1",
		AnswerText: "Go multiplexes goroutines onto OS threads via GMP.",
	}); err != nil {
		t.Fatalf("SubmitAnswer #1: %v", err)
	}

	// Turn 2 is the final turn (MaxTurns=2), but BuildReport transiently fails.
	ai.buildReportHook = func(_ context.Context, _ application.AIBuildReportReq) (application.AIBuildReportResp, error) {
		return application.AIBuildReportResp{}, domain.ErrAIUnavailable
	}
	if _, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sid,
		RequestID:  "req-final",
		AnswerText: "GIN indexes JSONB and arrays while B-Tree handles range queries.",
	}); !errors.Is(err, domain.ErrAIUnavailable) {
		t.Fatalf("expected ErrAIUnavailable from auto-End, got %v", err)
	}
	sessAfterFail, _ := repo.GetSession(ctx, sid)
	if !sessAfterFail.IsActive() {
		t.Fatalf("expected session to still be ACTIVE after BuildReport failure")
	}
	turnCallsBeforeRetry := ai.turnCalls.Load()

	// Clear transient BuildReport failure and retry SubmitAnswer with the same request_id.
	ai.buildReportHook = nil
	retryRes, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sid,
		RequestID:  "req-final",
		AnswerText: "GIN indexes JSONB and arrays while B-Tree handles range queries.",
	})
	if err != nil {
		t.Fatalf("idempotent retry of final turn failed: %v", err)
	}
	if ai.turnCalls.Load() != turnCallsBeforeRetry {
		t.Fatalf("idempotent retry must not re-invoke AI ConductTurn")
	}
	if !retryRes.IsCompleted || retryRes.Status != domain.SessionStatusCompleted {
		t.Fatalf("expected completed result on retry, got %+v", retryRes)
	}
	sessFinal, _ := repo.GetSession(ctx, sid)
	if !sessFinal.IsCompleted() {
		t.Fatalf("expected session COMPLETED after retry recovery")
	}
	if _, err := svc.GetReport(ctx, sid); err != nil {
		t.Fatalf("expected report available after retry recovery: %v", err)
	}
	if cv.PushedCount() != 1 {
		t.Fatalf("expected 1 CV evidence push after recovery, got %d", cv.PushedCount())
	}
}

func TestRetryPendingEvidenceSkipsWithoutServiceToken(t *testing.T) {
	repo := memory.NewRepo()
	ai := &aifake.Client{MaxTurns: 2}
	cv := &cvfake.Client{}
	clk := &fixedClock{t: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	svc, err := application.NewService(application.Deps{
		Repo:        repo,
		AI:          ai,
		CV:          cv,
		ReportCodec: codec.ProtoReportCodec{},
		Clock:       clk,
		IDs:         &seqID{},
		// ServiceTokens intentionally nil; AllowUnauthenticatedEvidenceRetry defaults to false.
	}, application.DefaultOptions())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	ctx := userCtx("33333333-3333-4333-8333-333333333333")
	startRes, _ := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	cv.PushErr = domain.ErrCVUnavailable
	if _, err := svc.EndSession(ctx, application.EndSessionInput{SessionID: startRes.Session.ID}); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
	cv.PushErr = nil

	synced := svc.RetryPendingEvidence(context.Background())
	if synced != 0 || cv.PushedCount() != 0 {
		t.Fatalf("expected retry skipped without service token; synced=%d pushed=%d", synced, cv.PushedCount())
	}
}

func TestStartSessionNoFirstQuestionDoesNotPersist(t *testing.T) {
	tests := []struct {
		name          string
		outOfKBSkills []domain.SkillRef
		wantMsg       string
	}{
		{
			name: "out of KB skills listed",
			outOfKBSkills: []domain.SkillRef{
				{SkillID: "go", Name: "go"},
				{SkillID: "concurrency", Name: "concurrency"},
			},
			wantMsg: "no questions available for skills: go, concurrency",
		},
		{
			name:          "bank exhausted without out of KB skills",
			outOfKBSkills: nil,
			wantMsg:       "no questions available",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo, ai, _, _ := newTestService(t)
			ai.base = &aifake.Client{
				MaxTurns:              2,
				ReturnNoFirstQuestion: true,
				OutOfKBSkills:         tc.outOfKBSkills,
			}

			ctx := userCtx("user-no-q")
			_, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
			if !errors.Is(err, domain.ErrNoQuestionsAvailable) {
				t.Fatalf("expected ErrNoQuestionsAvailable, got %v", err)
			}
			var de *domain.Error
			if !errors.As(err, &de) || de.Message != tc.wantMsg {
				t.Fatalf("expected domain error message %q, got %v", tc.wantMsg, err)
			}

			list, listErr := repo.ListSessions(ctx, "user-no-q", application.ListSessionsFilter{PageSize: 10})
			if listErr != nil {
				t.Fatalf("ListSessions: %v", listErr)
			}
			if len(list.Sessions) != 0 {
				t.Fatalf("expected no session persisted, got %d", len(list.Sessions))
			}
		})
	}
}

func TestSubmitAnswerGuardBlockTurnCountPolicy(t *testing.T) {
	svc, repo, ai, _, _ := newTestService(t)
	ctx := userCtx("user-guard-policy")

	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := startRes.Session.ID
	firstQ := startRes.Session.CurrentQuestion
	initialVer := startRes.Session.StateVersion

	// 1. Blocked with REPEAT: must not increment TurnCount, keeps current question.
	ai.conductTurnHook = func(_ context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error) {
		return application.AIConductTurnResp{
			State:        req.State,
			GuardVerdict: domain.GuardVerdictTooShort,
			GuardMessage: "Answer is too short.",
			Action:       domain.PolicyActionRepeat,
		}, nil
	}
	resRepeat, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-block-repeat",
		AnswerText: "ok",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer REPEAT: %v", err)
	}
	sess, _ := repo.GetSession(ctx, sessID)
	if sess.TurnCount != 0 {
		t.Fatalf("REPEAT block must not increment TurnCount, got %d", sess.TurnCount)
	}
	if sess.StateVersion != initialVer+1 {
		t.Fatalf("expected StateVersion=%d, got %d", initialVer+1, sess.StateVersion)
	}
	if sess.CurrentQuestion == nil || sess.CurrentQuestion.QuestionID != firstQ.QuestionID {
		t.Fatalf("REPEAT block should keep previous question, got %+v", sess.CurrentQuestion)
	}
	if resRepeat.NextQuestion == nil || resRepeat.NextQuestion.QuestionID != firstQ.QuestionID {
		t.Fatalf("REPEAT block result should return previous question, got %+v", resRepeat.NextQuestion)
	}

	// 2. Blocked with UNSPECIFIED: must not increment TurnCount.
	ai.conductTurnHook = func(_ context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error) {
		return application.AIConductTurnResp{
			State:        req.State,
			GuardVerdict: domain.GuardVerdictTooShort,
			Action:       domain.PolicyActionUnspecified,
		}, nil
	}
	if _, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-block-unspec",
		AnswerText: "no",
	}); err != nil {
		t.Fatalf("SubmitAnswer UNSPECIFIED: %v", err)
	}
	sess, _ = repo.GetSession(ctx, sessID)
	if sess.TurnCount != 0 {
		t.Fatalf("UNSPECIFIED block must not increment TurnCount, got %d", sess.TurnCount)
	}

	// 3. Second consecutive block (non-REPEAT, e.g. ADVANCE): increments TurnCount and moves to next question.
	nextQ := &domain.QuestionPrompt{
		QuestionID:   "q-next-2",
		CardID:       "card-2",
		SkillID:      "postgres",
		SkillName:    "PostgreSQL",
		QuestionText: "Explain GIN vs B-Tree.",
		PolicyAction: domain.PolicyActionAdvance,
	}
	ai.conductTurnHook = func(_ context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error) {
		return application.AIConductTurnResp{
			State:        req.State,
			GuardVerdict: domain.GuardVerdictTooShort,
			GuardMessage: "Moving on.",
			Action:       domain.PolicyActionAdvance,
			NextQuestion: nextQ,
		}, nil
	}
	resAdvance, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-block-advance",
		AnswerText: "still ok",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer blocked ADVANCE: %v", err)
	}
	sess, _ = repo.GetSession(ctx, sessID)
	if sess.TurnCount != 1 {
		t.Fatalf("non-REPEAT block must increment TurnCount to 1, got %d", sess.TurnCount)
	}
	if sess.CurrentQuestion == nil || sess.CurrentQuestion.QuestionID != "q-next-2" {
		t.Fatalf("expected CurrentQuestion=q-next-2, got %+v", sess.CurrentQuestion)
	}
	if resAdvance.NextQuestion == nil || resAdvance.NextQuestion.QuestionID != "q-next-2" {
		t.Fatalf("expected result NextQuestion=q-next-2, got %+v", resAdvance.NextQuestion)
	}

	// Idempotent replay of the counted blocked turn must not re-invoke AI or double-count.
	callsBeforeReplay := ai.turnCalls.Load()
	verBeforeReplay := sess.StateVersion
	resReplay, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-block-advance",
		AnswerText: "still ok",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer replay: %v", err)
	}
	if ai.turnCalls.Load() != callsBeforeReplay {
		t.Fatalf("idempotent replay must not re-invoke AI")
	}
	sess, _ = repo.GetSession(ctx, sessID)
	if sess.TurnCount != 1 || sess.StateVersion != verBeforeReplay {
		t.Fatalf("idempotent replay mutated TurnCount=%d StateVersion=%d", sess.TurnCount, sess.StateVersion)
	}
	if resReplay.NextQuestion == nil || resReplay.NextQuestion.QuestionID != "q-next-2" {
		t.Fatalf("unexpected replay result: %+v", resReplay)
	}

	// 4. Blocked turn that finishes the session: increments TurnCount and leaves no current question.
	ai.conductTurnHook = func(_ context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error) {
		return application.AIConductTurnResp{
			State:           req.State,
			GuardVerdict:    domain.GuardVerdictTooShort,
			GuardMessage:    "Session ended.",
			Action:          domain.PolicyActionEndSession,
			SessionFinished: true,
		}, nil
	}
	resEnd, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-block-end",
		AnswerText: "bye",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer blocked END_SESSION: %v", err)
	}
	if !resEnd.IsCompleted || resEnd.Status != domain.SessionStatusCompleted {
		t.Fatalf("expected session completed, got %+v", resEnd)
	}
	if resEnd.NextQuestion != nil {
		t.Fatalf("blocked turn finishing session must return nil NextQuestion, got %+v", resEnd.NextQuestion)
	}
	sess, _ = repo.GetSession(ctx, sessID)
	if sess.TurnCount != 2 {
		t.Fatalf("blocked END_SESSION must increment TurnCount to 2, got %d", sess.TurnCount)
	}
	if sess.CurrentQuestion != nil {
		t.Fatalf("blocked turn finishing session must leave CurrentQuestion nil, got %+v", sess.CurrentQuestion)
	}
}

func TestSubmitAnswerAndEndSessionCanceledPreservesState(t *testing.T) {
	svc, repo, ai, _, _ := newTestService(t)
	ctx := userCtx("user-cancel")

	startRes, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := startRes.Session.ID
	before, _ := repo.GetSession(ctx, sessID)

	// 1. Cancel SubmitAnswer while AI ConductTurn is in flight.
	submitCtx, cancelSubmit := context.WithCancel(ctx)
	ai.conductTurnHook = func(c context.Context, _ application.AIConductTurnReq) (application.AIConductTurnResp, error) {
		cancelSubmit()
		<-c.Done()
		return application.AIConductTurnResp{}, fmt.Errorf("ai ConductTurn: %w", context.Canceled)
	}
	_, err = svc.SubmitAnswer(submitCtx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-cancel-1",
		AnswerText: "Detailed answer that gets canceled mid-flight.",
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from SubmitAnswer, got %v", err)
	}
	afterSubmitCancel, _ := repo.GetSession(ctx, sessID)
	if afterSubmitCancel.StateVersion != before.StateVersion || afterSubmitCancel.TurnCount != before.TurnCount || !afterSubmitCancel.IsActive() {
		t.Fatalf("canceled SubmitAnswer mutated session: before=%+v after=%+v", before, afterSubmitCancel)
	}
	if _, found, err := repo.GetTurnByRequestID(ctx, sessID, "req-cancel-1"); err != nil || found {
		t.Fatalf("expected no stored turn after canceled SubmitAnswer, found=%v err=%v", found, err)
	}

	// Retry SubmitAnswer with same request_id succeeds.
	ai.conductTurnHook = nil
	if _, err := svc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  sessID,
		RequestID:  "req-cancel-1",
		AnswerText: "Detailed answer on retry after cancel.",
	}); err != nil {
		t.Fatalf("retry SubmitAnswer after cancel failed: %v", err)
	}
	afterRetry, _ := repo.GetSession(ctx, sessID)
	if afterRetry.TurnCount != 1 {
		t.Fatalf("expected TurnCount=1 after retry, got %d", afterRetry.TurnCount)
	}

	// 2. Cancel EndSession while AI BuildReport is in flight.
	endCtx, cancelEnd := context.WithCancel(ctx)
	ai.buildReportHook = func(c context.Context, _ application.AIBuildReportReq) (application.AIBuildReportResp, error) {
		cancelEnd()
		<-c.Done()
		return application.AIBuildReportResp{}, fmt.Errorf("ai BuildReport: %w", context.Canceled)
	}
	_, err = svc.EndSession(endCtx, application.EndSessionInput{SessionID: sessID, Reason: "user_end"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from EndSession, got %v", err)
	}
	afterEndCancel, _ := repo.GetSession(ctx, sessID)
	if afterEndCancel.StateVersion != afterRetry.StateVersion || !afterEndCancel.IsActive() {
		t.Fatalf("canceled EndSession mutated session: before=%+v after=%+v", afterRetry, afterEndCancel)
	}

	// Retry EndSession succeeds.
	ai.buildReportHook = nil
	rep, err := svc.EndSession(ctx, application.EndSessionInput{SessionID: sessID, Reason: "user_end"})
	if err != nil {
		t.Fatalf("retry EndSession after cancel failed: %v", err)
	}
	if rep.SessionID != sessID {
		t.Fatalf("unexpected report session id %q", rep.SessionID)
	}
	afterEndRetry, _ := repo.GetSession(ctx, sessID)
	if !afterEndRetry.IsCompleted() {
		t.Fatalf("expected session COMPLETED after EndSession retry")
	}
}

func TestStartSessionTurnLimit(t *testing.T) {
	svc, _, ai, _, _ := newTestService(t)
	ctx := userCtx("user-turn-limit")

	// Explicit turn_limit is forwarded to AI InitSession.
	if _, err := svc.StartSession(ctx, application.StartSessionInput{
		CVID:      "11111111-1111-4111-8111-111111111111",
		JDID:      "22222222-2222-4222-8222-222222222222",
		TurnLimit: 5,
	}); err != nil {
		t.Fatalf("StartSession(turn_limit=5): %v", err)
	}
	if ai.lastMaxTurns != 5 {
		t.Fatalf("AI InitSession MaxTurns = %d, want 5", ai.lastMaxTurns)
	}

	// Zero keeps DefaultMaxTurns (0).
	if _, err := svc.StartSession(ctx, application.StartSessionInput{
		CVID:      "11111111-1111-4111-8111-111111111111",
		JDID:      "22222222-2222-4222-8222-222222222222",
		TurnLimit: 0,
	}); err != nil {
		t.Fatalf("StartSession(turn_limit=0): %v", err)
	}
	if ai.lastMaxTurns != 0 {
		t.Fatalf("AI InitSession MaxTurns = %d, want 0", ai.lastMaxTurns)
	}

	// Upper boundary (30) is accepted.
	if _, err := svc.StartSession(ctx, application.StartSessionInput{
		CVID:      "11111111-1111-4111-8111-111111111111",
		JDID:      "22222222-2222-4222-8222-222222222222",
		TurnLimit: 30,
	}); err != nil {
		t.Fatalf("StartSession(turn_limit=30): %v", err)
	}
	if ai.lastMaxTurns != 30 {
		t.Fatalf("AI InitSession MaxTurns = %d, want 30", ai.lastMaxTurns)
	}

	callsBeforeInvalid := ai.initCalls.Load()

	// Negative value is rejected with ErrInvalidArgument.
	if _, err := svc.StartSession(ctx, application.StartSessionInput{
		CVID:      "11111111-1111-4111-8111-111111111111",
		JDID:      "22222222-2222-4222-8222-222222222222",
		TurnLimit: -1,
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("StartSession(turn_limit=-1) err = %v, want ErrInvalidArgument", err)
	}

	// Value above 30 is rejected with ErrInvalidArgument.
	if _, err := svc.StartSession(ctx, application.StartSessionInput{
		CVID:      "11111111-1111-4111-8111-111111111111",
		JDID:      "22222222-2222-4222-8222-222222222222",
		TurnLimit: 31,
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("StartSession(turn_limit=31) err = %v, want ErrInvalidArgument", err)
	}

	if ai.initCalls.Load() != callsBeforeInvalid {
		t.Fatalf("expected invalid turn_limit not to call AI InitSession")
	}
}

func TestStartSessionMaxTurnsPersisted(t *testing.T) {
	svc, repo, _, _, _ := newTestService(t)
	ctx := userCtx("user-max-turns")

	// Start with 7 turns -> GetSession and ListSessions return 7.
	started, err := svc.StartSession(ctx, application.StartSessionInput{
		CVID:      "11111111-1111-4111-8111-111111111111",
		JDID:      "22222222-2222-4222-8222-222222222222",
		TurnLimit: 7,
	})
	if err != nil {
		t.Fatalf("StartSession(turn_limit=7): %v", err)
	}
	if started.Session.MaxTurns != 7 {
		t.Fatalf("StartSession Session.MaxTurns = %d, want 7", started.Session.MaxTurns)
	}

	got, err := svc.GetSession(ctx, started.Session.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.MaxTurns != 7 {
		t.Fatalf("GetSession MaxTurns = %d, want 7", got.MaxTurns)
	}

	// Simulate an older row created before max_turns existed (MaxTurns == 0).
	oldSess := domain.Session{
		ID:           "99999999-9999-4999-8999-999999999999",
		UserID:       "user-max-turns",
		CVID:         "11111111-1111-4111-8111-111111111111",
		JDID:         "22222222-2222-4222-8222-222222222222",
		Status:       domain.SessionStatusActive,
		StateVersion: 1,
		StartedAt:    time.Now().UTC().Add(-time.Hour),
	}
	if err := repo.CreateSession(ctx, oldSess, nil); err != nil {
		t.Fatalf("CreateSession old row: %v", err)
	}

	gotOld, err := svc.GetSession(ctx, oldSess.ID)
	if err != nil {
		t.Fatalf("GetSession old row: %v", err)
	}
	if gotOld.MaxTurns != 0 {
		t.Fatalf("GetSession old row MaxTurns = %d, want 0", gotOld.MaxTurns)
	}

	listed, err := svc.ListSessions(ctx, application.ListSessionsInput{PageSize: 10})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	byID := map[string]int32{}
	for _, s := range listed.Sessions {
		byID[s.ID] = s.MaxTurns
	}
	if byID[started.Session.ID] != 7 {
		t.Fatalf("ListSessions[%s].MaxTurns = %d, want 7", started.Session.ID, byID[started.Session.ID])
	}
	if byID[oldSess.ID] != 0 {
		t.Fatalf("ListSessions[%s].MaxTurns = %d, want 0", oldSess.ID, byID[oldSess.ID])
	}
}
