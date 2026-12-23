package application_test

import (
	"context"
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

type fixedRand struct{ v float64 }

func (r fixedRand) Float64() float64 { return r.v }

type evidenceEnv struct {
	svc  *application.Service
	repo *memory.Repo
	cv   *cvfake.Client
	clk  *fixedClock
}

func newEvidenceEnv(t *testing.T, tokens application.ServiceTokenProvider) evidenceEnv {
	t.Helper()
	repo := memory.NewRepo()
	cv := &cvfake.Client{}
	clk := &fixedClock{t: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	opt := application.DefaultOptions()
	opt.EvidenceBackoffBase = 30 * time.Second
	opt.EvidenceBackoffMax = time.Hour
	opt.EvidenceMaxAttempts = 8
	svc, err := application.NewService(application.Deps{
		Repo:          repo,
		AI:            &aifake.Client{MaxTurns: 2},
		CV:            cv,
		ServiceTokens: tokens,
		ReportCodec:   codec.ProtoReportCodec{},
		Clock:         clk,
		Rand:          fixedRand{v: 0}, // jitter factor 0.5 -> delay = half the exponential step
		IDs:           &seqID{},
	}, opt)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return evidenceEnv{svc: svc, repo: repo, cv: cv, clk: clk}
}

func (e evidenceEnv) endNewSession(t *testing.T, userID string) string {
	t.Helper()
	ctx := userCtx(userID)
	res, err := e.svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if _, err := e.svc.EndSession(ctx, application.EndSessionInput{SessionID: res.Session.ID}); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
	return res.Session.ID
}

func TestEndSessionPushUsesServiceTokenNotUserJWT(t *testing.T) {
	env := newEvidenceEnv(t, auth.FakeServiceTokenProvider{})
	env.endNewSession(t, "user-1")
	if len(env.cv.PushedTokens) != 1 || env.cv.PushedTokens[0] != serviceToken {
		t.Fatalf("want service token %q, got %v", serviceToken, env.cv.PushedTokens)
	}
}

func TestEndSessionWithoutProviderNeverForwardsUserJWT(t *testing.T) {
	env := newEvidenceEnv(t, nil)
	id := env.endNewSession(t, "user-1")
	if env.cv.Calls() != 0 {
		t.Fatalf("expected no CV call without service credentials, got %d", env.cv.Calls())
	}
	sess, _ := env.repo.GetSession(context.Background(), id)
	if !sess.EvidencePending || sess.EvidenceFailed {
		t.Fatalf("expected evidence left pending, got %+v", sess)
	}
}

func TestPermanentCVErrorMarksFailedAndIsNotRetried(t *testing.T) {
	env := newEvidenceEnv(t, auth.FakeServiceTokenProvider{})
	env.cv.PushErr = fmt.Errorf("cv: %w", domain.ErrCVRejected)
	id := env.endNewSession(t, "user-1")

	sess, _ := env.repo.GetSession(context.Background(), id)
	if !sess.EvidenceFailed || !sess.EvidencePending || sess.EvidenceAttempts != 1 {
		t.Fatalf("expected failed after 1 attempt, got %+v", sess)
	}
	env.clk.t = env.clk.t.Add(24 * time.Hour)
	env.cv.PushErr = nil
	if n := env.svc.RetryPendingEvidence(context.Background()); n != 0 || env.cv.Calls() != 1 {
		t.Fatalf("failed session must not be retried: synced=%d calls=%d", n, env.cv.Calls())
	}
}

func TestEvidenceBackoffScheduleAndMaxAttempts(t *testing.T) {
	env := newEvidenceEnv(t, auth.FakeServiceTokenProvider{})
	env.cv.PushErr = domain.ErrCVUnavailable
	id := env.endNewSession(t, "user-1")
	ctx := context.Background()

	// rand=0 -> factor 0.5: delay(n) = min(30s*2^(n-1), 1h) / 2.
	want := []time.Duration{15 * time.Second, 30 * time.Second, 60 * time.Second, 120 * time.Second,
		240 * time.Second, 480 * time.Second, 960 * time.Second}
	for i, d := range want {
		sess, _ := env.repo.GetSession(ctx, id)
		if sess.EvidenceFailed || sess.EvidenceAttempts != i+1 {
			t.Fatalf("step %d: unexpected %+v", i, sess)
		}
		if got := sess.EvidenceNextAt.Sub(env.clk.t); got != d {
			t.Fatalf("attempt %d: backoff %v, want %v", i+1, got, d)
		}
		// Not due yet one second before next_at: no CV call.
		before := env.cv.Calls()
		env.clk.t = sess.EvidenceNextAt.Add(-time.Second)
		env.svc.RetryPendingEvidence(ctx)
		if env.cv.Calls() != before {
			t.Fatalf("attempt %d: retried before backoff elapsed", i+1)
		}
		env.clk.t = *sess.EvidenceNextAt
		env.svc.RetryPendingEvidence(ctx)
		if env.cv.Calls() != before+1 {
			t.Fatalf("attempt %d: expected one retry when due", i+1)
		}
	}
	sess, _ := env.repo.GetSession(ctx, id)
	if !sess.EvidenceFailed || sess.EvidenceAttempts != 8 {
		t.Fatalf("expected abandoned after 8 attempts, got %+v", sess)
	}
}

func TestFailingSessionsDoNotStarveNewOnes(t *testing.T) {
	env := newEvidenceEnv(t, auth.FakeServiceTokenProvider{})
	ctx := context.Background()
	base := env.clk.t.Add(-48 * time.Hour)

	addPending := func(id string, started time.Time) {
		s := domain.NewSession(id, "user-x", domain.CandidateProfile{CVID: "cv", JDID: "jd"}, []byte("s"), 1, nil, nil, nil, nil, started)
		if err := env.repo.CreateSession(ctx, s, nil); err != nil {
			t.Fatal(err)
		}
		s.Status = domain.SessionStatusCompleted
		s.EvidencePending = true
		s.StateVersion = 2
		rep := domain.Report{SessionID: id, Status: domain.SessionStatusCompleted, CreatedAt: started}
		if err := env.repo.CompleteSessionWithReport(ctx, 1, s, rep); err != nil {
			t.Fatal(err)
		}
	}
	env.cv.PushErrBySession = map[string]error{}
	for i := 0; i < 55; i++ {
		id := fmt.Sprintf("old-%02d", i)
		addPending(id, base.Add(time.Duration(i)*time.Minute))
		env.cv.PushErrBySession[id] = domain.ErrCVUnavailable
	}
	addPending("fresh", env.clk.t.Add(-time.Hour))

	// Tick 1 handles the oldest 50 (all fail and back off); "fresh" is behind them.
	if n := env.svc.RetryPendingEvidence(ctx); n != 0 || env.cv.Calls() != 50 {
		t.Fatalf("tick 1: synced=%d calls=%d", n, env.cv.Calls())
	}
	// Tick 2: failing ones are backing off, so the rest (5 old + fresh) are processed; fresh syncs.
	if n := env.svc.RetryPendingEvidence(ctx); n != 1 {
		t.Fatalf("tick 2: expected fresh session synced, got %d", n)
	}
	fresh, _ := env.repo.GetSession(ctx, "fresh")
	if fresh.EvidencePending {
		t.Fatalf("fresh session should be synced")
	}
	// Tick 3: everything left is backing off.
	before := env.cv.Calls()
	env.svc.RetryPendingEvidence(ctx)
	if env.cv.Calls() != before {
		t.Fatalf("tick 3: backed-off sessions retried early")
	}
}

// scriptedCV is a CVClient whose push behaviour is supplied by the test.
type scriptedCV struct {
	cvfake.Client
	push func(ctx context.Context, req application.CVPushEvidenceReq) (uint32, error)
}

func (c *scriptedCV) PushSessionEvidence(ctx context.Context, req application.CVPushEvidenceReq) (uint32, error) {
	return c.push(ctx, req)
}

type rotatingTokens struct {
	n           int
	invalidated int
}

func (r *rotatingTokens) ServiceToken(context.Context) (string, error) {
	return fmt.Sprintf("tok-%d", r.n), nil
}
func (r *rotatingTokens) Invalidate() { r.invalidated++; r.n++ }

type failingTokens struct{}

func (failingTokens) ServiceToken(context.Context) (string, error) {
	return "", domain.ErrAuthUnavailable
}
func (failingTokens) Invalidate() {}

func newScriptedService(t *testing.T, cv application.CVClient, tokens application.ServiceTokenProvider) (*application.Service, *memory.Repo, *fixedClock) {
	t.Helper()
	repo := memory.NewRepo()
	clk := &fixedClock{t: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	svc, err := application.NewService(application.Deps{
		Repo: repo, AI: &aifake.Client{MaxTurns: 2}, CV: cv, ServiceTokens: tokens,
		ReportCodec: codec.ProtoReportCodec{}, Clock: clk, Rand: fixedRand{}, IDs: &seqID{},
	}, application.DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	return svc, repo, clk
}

func seedPending(t *testing.T, repo *memory.Repo, id string, started time.Time) {
	t.Helper()
	ctx := context.Background()
	s := domain.NewSession(id, "user-x", domain.CandidateProfile{CVID: "cv", JDID: "jd"}, []byte("s"), 1, nil, nil, nil, nil, started)
	if err := repo.CreateSession(ctx, s, nil); err != nil {
		t.Fatal(err)
	}
	s.Status = domain.SessionStatusCompleted
	s.EvidencePending = true
	s.StateVersion = 2
	if err := repo.CompleteSessionWithReport(ctx, 1, s, domain.Report{SessionID: id, CreatedAt: started}); err != nil {
		t.Fatal(err)
	}
}

func TestUnauthenticatedInvalidatesTokenAndRetriesOnce(t *testing.T) {
	var seen []string
	cv := &scriptedCV{}
	cv.push = func(ctx context.Context, _ application.CVPushEvidenceReq) (uint32, error) {
		tok := application.RawTokenFrom(ctx)
		seen = append(seen, tok)
		if tok == "tok-0" {
			return 0, fmt.Errorf("cv: %w", domain.ErrUnauthenticated)
		}
		return 1, nil
	}
	tokens := &rotatingTokens{}
	svc, repo, _ := newScriptedService(t, cv, tokens)
	ctx := userCtx("user-1")
	res, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.EndSession(ctx, application.EndSessionInput{SessionID: res.Session.ID}); err != nil {
		t.Fatal(err)
	}
	if tokens.invalidated != 1 || len(seen) != 2 || seen[0] != "tok-0" || seen[1] != "tok-1" {
		t.Fatalf("want invalidate once and retry with fresh token; invalidated=%d seen=%v", tokens.invalidated, seen)
	}
	sess, _ := repo.GetSession(context.Background(), res.Session.ID)
	if sess.EvidencePending || sess.EvidenceFailed {
		t.Fatalf("expected synced after refresh, got %+v", sess)
	}
}

func TestUnauthenticatedAfterRefreshBacksOffNotFailed(t *testing.T) {
	cv := &scriptedCV{push: func(context.Context, application.CVPushEvidenceReq) (uint32, error) {
		return 0, fmt.Errorf("cv: %w", domain.ErrUnauthenticated)
	}}
	svc, repo, _ := newScriptedService(t, cv, &rotatingTokens{})
	ctx := userCtx("user-1")
	res, _ := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if _, err := svc.EndSession(ctx, application.EndSessionInput{SessionID: res.Session.ID}); err != nil {
		t.Fatal(err)
	}
	sess, _ := repo.GetSession(context.Background(), res.Session.ID)
	if !sess.EvidencePending || sess.EvidenceFailed || sess.EvidenceAttempts != 1 || sess.EvidenceNextAt == nil {
		t.Fatalf("UNAUTHENTICATED must be transient with backoff, got %+v", sess)
	}
}

func TestWorkerClaimPreventsDoublePush(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls int32
	cv := &scriptedCV{}
	cv.push = func(context.Context, application.CVPushEvidenceReq) (uint32, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(entered)
		}
		<-release
		return 1, nil
	}
	svc, repo, _ := newScriptedService(t, cv, auth.FakeServiceTokenProvider{})
	seedPending(t, repo, "s1", time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC))

	done := make(chan int)
	go func() { done <- svc.RetryPendingEvidence(context.Background()) }()
	<-entered
	if n := svc.RetryPendingEvidence(context.Background()); n != 0 {
		t.Fatalf("second worker must not claim a leased session, synced=%d", n)
	}
	close(release)
	if n := <-done; n != 1 {
		t.Fatalf("first worker should sync 1, got %d", n)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("expected exactly 1 push, got %d", got)
	}
}

func TestCompletionLeasesSessionAgainstWorker(t *testing.T) {
	cv := &cvfake.Client{}
	// Token issuance fails on the request path, leaving the session pending with a lease.
	svc, repo, clk := newScriptedService(t, cv, failingTokens{})
	ctx := userCtx("user-1")
	res, _ := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if _, err := svc.EndSession(ctx, application.EndSessionInput{SessionID: res.Session.ID}); err != nil {
		t.Fatal(err)
	}
	sess, _ := repo.GetSession(context.Background(), res.Session.ID)
	if sess.EvidenceNextAt == nil || !sess.EvidenceNextAt.After(clk.t) {
		t.Fatalf("completion must set a lease in the future, got %+v", sess.EvidenceNextAt)
	}
	svc.RetryPendingEvidence(context.Background())
	if cv.Calls() != 0 {
		t.Fatalf("worker must not touch a leased session, calls=%d", cv.Calls())
	}
}

func TestCanceledContextDoesNotBurnAttempts(t *testing.T) {
	entered := make(chan struct{})
	cv := &scriptedCV{}
	cv.push = func(ctx context.Context, _ application.CVPushEvidenceReq) (uint32, error) {
		close(entered)
		<-ctx.Done()
		return 0, fmt.Errorf("cv: %w", domain.ErrCVUnavailable)
	}
	svc, repo, _ := newScriptedService(t, cv, auth.FakeServiceTokenProvider{})
	seedPending(t, repo, "s1", time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC))

	wctx, cancel := context.WithCancel(context.Background())
	done := make(chan int)
	go func() { done <- svc.RetryPendingEvidence(wctx) }()
	<-entered
	cancel()
	if n := <-done; n != 0 {
		t.Fatalf("synced=%d", n)
	}
	sess, _ := repo.GetSession(context.Background(), "s1")
	if sess.EvidenceAttempts != 0 || sess.EvidenceFailed || !sess.EvidencePending {
		t.Fatalf("cancellation must not count as an attempt: %+v", sess)
	}
}
