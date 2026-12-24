package grpcapi_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	commonpb "github.com/NgMinPhuc/Interview-service/gen/proto/common"
	identitypb "github.com/NgMinPhuc/Interview-service/gen/proto/identity"
	interviewpb "github.com/NgMinPhuc/Interview-service/gen/proto/interview"
	grpcapi "github.com/NgMinPhuc/Interview-service/internal/api/grpc"
	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
	aifake "github.com/NgMinPhuc/Interview-service/internal/infrastructure/ai/fake"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/auth"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/codec"
	cvfake "github.com/NgMinPhuc/Interview-service/internal/infrastructure/cv/fake"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/memory"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/system"
)

type staticJWKS struct{ keys []*identitypb.Jwk }

func (s staticJWKS) GetJwks(_ context.Context) ([]*identitypb.Jwk, error) { return s.keys, nil }

type testHarness struct {
	client interviewpb.InterviewServiceClient
	health healthpb.HealthClient
	priv   *rsa.PrivateKey
	ai     *aifake.Client
}

func newBufconnHarness(t *testing.T) *testHarness {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa key: %v", err)
	}
	pub := &priv.PublicKey
	jwk := &identitypb.Jwk{
		Kty: "RSA",
		Kid: "test-kid",
		Use: "sig",
		Alg: "RS256",
		N:   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}

	verifier := auth.NewJWKSVerifier(staticJWKS{keys: []*identitypb.Jwk{jwk}}, auth.JWKSVerifierOptions{})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	fakeAI := &aifake.Client{MaxTurns: 3}
	svc, err := application.NewService(application.Deps{
		Repo:        memory.NewRepo(),
		AI:          fakeAI,
		CV:          &cvfake.Client{},
		ReportCodec: codec.ProtoReportCodec{},
		Clock:       system.Clock{},
		IDs:         system.UUIDGenerator{},
		Logger:      log,
	}, application.DefaultOptions())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	srv, hs := grpcapi.NewServer(svc, application.NewAuthenticator(verifier), log)
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)

	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.Stop()
		_ = lis.Close()
	})

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial bufconn: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return &testHarness{
		client: interviewpb.NewInterviewServiceClient(conn),
		health: healthpb.NewHealthClient(conn),
		priv:   priv,
		ai:     fakeAI,
	}
}

func (h *testHarness) authCtx(t *testing.T, userID string, roles []string, exp time.Time) context.Context {
	t.Helper()
	hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "test-kid"})
	clm, _ := json.Marshal(map[string]any{
		"sub":    userID,
		"userId": userID,
		"roles":  roles,
		"exp":    exp.Unix(),
	})
	input := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(clm)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, h.priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	tok := input + "." + base64.RawURLEncoding.EncodeToString(sig)
	return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+tok)
}

func TestAllSevenRPCsAndAuthInterceptor(t *testing.T) {
	h := newBufconnHarness(t)

	// 0. Health check works without auth.
	hResp, err := h.health.Check(context.Background(), &healthpb.HealthCheckRequest{})
	if err != nil || hResp.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("health check failed: %v %v", hResp, err)
	}

	// 1. Missing / malformed / expired token -> Unauthenticated.
	if _, err := h.client.StartSession(context.Background(), &interviewpb.StartSessionRequest{CvId: "11111111-1111-4111-8111-111111111111", JdId: "22222222-2222-4222-8222-222222222222"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated without token, got %v", status.Code(err))
	}
	badCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer not.a.jwt")
	if _, err := h.client.StartSession(badCtx, &interviewpb.StartSessionRequest{CvId: "11111111-1111-4111-8111-111111111111", JdId: "22222222-2222-4222-8222-222222222222"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated for bad token, got %v", status.Code(err))
	}
	expCtx := h.authCtx(t, "33333333-3333-4333-8333-333333333333", []string{"CANDIDATE"}, time.Now().Add(-time.Minute))
	if _, err := h.client.StartSession(expCtx, &interviewpb.StartSessionRequest{CvId: "11111111-1111-4111-8111-111111111111", JdId: "22222222-2222-4222-8222-222222222222"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated for expired token, got %v", status.Code(err))
	}

	ctxA := h.authCtx(t, "33333333-3333-4333-8333-333333333333", []string{"CANDIDATE"}, time.Now().Add(time.Hour))
	ctxB := h.authCtx(t, "44444444-4444-4444-8444-444444444444", []string{"CANDIDATE"}, time.Now().Add(time.Hour))
	ctxSvc := h.authCtx(t, "identity-service", []string{"SERVICE"}, time.Now().Add(time.Hour))

	// 2. StartSession.
	startResp, err := h.client.StartSession(ctxA, &interviewpb.StartSessionRequest{CvId: "11111111-1111-4111-8111-111111111111", JdId: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sid := startResp.GetSessionId()
	if sid == "" || startResp.GetStatus() != interviewpb.SessionStatus_SESSION_STATUS_ACTIVE || startResp.GetFirstQuestion() == nil {
		t.Fatalf("unexpected StartSessionResponse: %+v", startResp)
	}

	// 3. Cross-user access denied (indistinguishable from unknown session).
	if _, err := h.client.GetSession(ctxB, &interviewpb.GetSessionRequest{SessionId: sid}); status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound for cross-user GetSession, got %v", status.Code(err))
	}

	// 4. SubmitAnswer + idempotent retry.
	sub1, err := h.client.SubmitAnswer(ctxA, &interviewpb.SubmitAnswerRequest{
		SessionId:  sid,
		RequestId:  "req-1",
		AnswerText: "Go's scheduler uses G, M, and P with work-stealing queues.",
	})
	if err != nil {
		t.Fatalf("SubmitAnswer: %v", err)
	}
	if sub1.GetGuardVerdict() != commonpb.GuardVerdict_GUARD_VERDICT_PASS || sub1.GetNextQuestion() == nil {
		t.Fatalf("unexpected SubmitAnswerResponse: %+v", sub1)
	}
	sub1Retry, err := h.client.SubmitAnswer(ctxA, &interviewpb.SubmitAnswerRequest{
		SessionId:  sid,
		RequestId:  "req-1",
		AnswerText: "Go's scheduler uses G, M, and P with work-stealing queues.",
	})
	if err != nil || sub1Retry.GetNextQuestion().GetQuestionId() != sub1.GetNextQuestion().GetQuestionId() {
		t.Fatalf("idempotent SubmitAnswer failed: %+v %v", sub1Retry, err)
	}

	// 5. GetSession.
	gotSess, err := h.client.GetSession(ctxA, &interviewpb.GetSessionRequest{SessionId: sid})
	if err != nil || gotSess.GetTurnCount() != 1 {
		t.Fatalf("GetSession failed: %+v %v", gotSess, err)
	}

	// 6. EndSession + GetReport.
	endResp, err := h.client.EndSession(ctxA, &interviewpb.EndSessionRequest{SessionId: sid, Reason: "candidate_ended"})
	if err != nil || endResp.GetReport().GetSessionId() != sid {
		t.Fatalf("EndSession failed: %+v %v", endResp, err)
	}
	repResp, err := h.client.GetReport(ctxA, &interviewpb.GetReportRequest{SessionId: sid})
	if err != nil || repResp.GetReport().GetStatus() != interviewpb.SessionStatus_SESSION_STATUS_COMPLETED {
		t.Fatalf("GetReport failed: %+v %v", repResp, err)
	}

	// 7. ListSessions with status_filter.
	completed := interviewpb.SessionStatus_SESSION_STATUS_COMPLETED
	listResp, err := h.client.ListSessions(ctxA, &interviewpb.ListSessionsRequest{
		Page:         &commonpb.PageRequest{PageSize: 10},
		StatusFilter: &completed,
	})
	if err != nil || len(listResp.GetSessions()) != 1 {
		t.Fatalf("ListSessions failed: %+v %v", listResp, err)
	}

	// 7b. AdminListSessions & AdminGetReport: candidate denied, ADMIN allowed.
	ctxAdmin := h.authCtx(t, "admin-1", []string{"ADMIN"}, time.Now().Add(time.Hour))
	if _, err := h.client.AdminListSessions(ctxA, &interviewpb.AdminListSessionsRequest{UserId: "33333333-3333-4333-8333-333333333333"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied for candidate AdminListSessions, got %v", status.Code(err))
	}
	adminListResp, err := h.client.AdminListSessions(ctxAdmin, &interviewpb.AdminListSessionsRequest{UserId: "33333333-3333-4333-8333-333333333333"})
	if err != nil || len(adminListResp.GetSessions()) != 1 {
		t.Fatalf("AdminListSessions failed: %+v %v", adminListResp, err)
	}
	if _, err := h.client.AdminGetReport(ctxA, &interviewpb.AdminGetReportRequest{
		SessionId: sid,
		View:      interviewpb.ReportView_REPORT_VIEW_USER,
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied for candidate AdminGetReport, got %v", status.Code(err))
	}
	adminRepResp, err := h.client.AdminGetReport(ctxAdmin, &interviewpb.AdminGetReportRequest{
		SessionId: sid,
		View:      interviewpb.ReportView_REPORT_VIEW_RECRUITER,
	})
	if err != nil || adminRepResp.GetReport().GetSessionId() != sid || adminRepResp.GetView() != interviewpb.ReportView_REPORT_VIEW_RECRUITER {
		t.Fatalf("AdminGetReport failed: %+v %v", adminRepResp, err)
	}

	// 8. PurgeUser: candidate denied, SERVICE allowed.
	if _, err := h.client.PurgeUser(ctxA, &interviewpb.PurgeUserRequest{UserId: "33333333-3333-4333-8333-333333333333"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied for candidate PurgeUser, got %v", status.Code(err))
	}
	purgeResp, err := h.client.PurgeUser(ctxSvc, &interviewpb.PurgeUserRequest{UserId: "33333333-3333-4333-8333-333333333333"})
	if err != nil || purgeResp.GetDeletedSessions() != 1 {
		t.Fatalf("PurgeUser failed: %+v %v", purgeResp, err)
	}
}

func TestStartSessionNoFirstQuestionReturnsFailedPrecondition(t *testing.T) {
	h := newBufconnHarness(t)
	h.ai.ReturnNoFirstQuestion = true
	h.ai.OutOfKBSkills = []domain.SkillRef{
		{SkillID: "go", Name: "go"},
		{SkillID: "concurrency", Name: "concurrency"},
	}

	ctx := h.authCtx(t, "user-no-q", []string{"CANDIDATE"}, time.Now().Add(time.Hour))
	_, err := h.client.StartSession(ctx, &interviewpb.StartSessionRequest{CvId: "11111111-1111-4111-8111-111111111111", JdId: "22222222-2222-4222-8222-222222222222"})
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition, got %v", err)
	}
	wantMsg := "no questions available for skills: go, concurrency"
	if st.Message() != wantMsg {
		t.Fatalf("expected message %q, got %q", wantMsg, st.Message())
	}

	listResp, err := h.client.ListSessions(ctx, &interviewpb.ListSessionsRequest{
		Page: &commonpb.PageRequest{PageSize: 10},
	})
	if err != nil {
		t.Fatalf("ListSessions failed: %v", err)
	}
	if len(listResp.GetSessions()) != 0 {
		t.Fatalf("expected 0 persisted sessions, got %d", len(listResp.GetSessions()))
	}
}

func TestRejectsNULAndInvalidIDsBeforeAIOrDB(t *testing.T) {
	h := newBufconnHarness(t)
	ctx := h.authCtx(t, "33333333-3333-4333-8333-333333333333", []string{"CANDIDATE"}, time.Now().Add(time.Hour))
	ctxAdmin := h.authCtx(t, "77777777-7777-4777-8777-777777777777", []string{"ADMIN"}, time.Now().Add(time.Hour))

	// NUL in answer_text rejected with InvalidArgument.
	if _, err := h.client.SubmitAnswer(ctx, &interviewpb.SubmitAnswerRequest{
		SessionId:  "11111111-1111-4111-8111-111111111111",
		RequestId:  "req-nul",
		AnswerText: "hello\x00world",
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for NUL in answer_text, got %v", err)
	}

	// NUL in nested page_token rejected with InvalidArgument by shared interceptor.
	if _, err := h.client.ListSessions(ctx, &interviewpb.ListSessionsRequest{
		Page: &commonpb.PageRequest{PageSize: 10, PageToken: "bad\x00tok"},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for NUL in page_token, got %v", err)
	}

	// NUL in EndSession.reason rejected with InvalidArgument.
	if _, err := h.client.EndSession(ctx, &interviewpb.EndSessionRequest{
		SessionId: "11111111-1111-4111-8111-111111111111",
		Reason:    "done\x00now",
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for NUL in reason, got %v", err)
	}

	// B11: AdminListSessions with non-UUID user_id="abc" rejected with InvalidArgument.
	if _, err := h.client.AdminListSessions(ctxAdmin, &interviewpb.AdminListSessionsRequest{
		UserId: "abc",
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for AdminListSessions user_id=abc, got %v", err)
	}

	// Non-UUID session_id in GetSession rejected with InvalidArgument.
	if _, err := h.client.GetSession(ctx, &interviewpb.GetSessionRequest{
		SessionId: "not-a-uuid",
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for GetSession non-UUID, got %v", err)
	}
}

func TestSessionSummaryMaxTurns(t *testing.T) {
	h := newBufconnHarness(t)
	userID := "33333333-3333-4333-8333-333333333333"
	ctxUser := h.authCtx(t, userID, []string{"CANDIDATE"}, time.Now().Add(time.Hour))
	ctxAdmin := h.authCtx(t, "77777777-7777-4777-8777-777777777777", []string{"ADMIN"}, time.Now().Add(time.Hour))

	startResp, err := h.client.StartSession(ctxUser, &interviewpb.StartSessionRequest{
		CvId:      "11111111-1111-4111-8111-111111111111",
		JdId:      "22222222-2222-4222-8222-222222222222",
		TurnLimit: 7,
	})
	if err != nil {
		t.Fatalf("StartSession(turn_limit=7): %v", err)
	}

	listResp, err := h.client.ListSessions(ctxUser, &interviewpb.ListSessionsRequest{
		Page: &commonpb.PageRequest{PageSize: 10},
	})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(listResp.GetSessions()) != 1 || listResp.GetSessions()[0].GetSessionId() != startResp.GetSessionId() {
		t.Fatalf("unexpected ListSessions response: %+v", listResp.GetSessions())
	}
	if got := listResp.GetSessions()[0].GetMaxTurns(); got != 7 {
		t.Fatalf("ListSessions SessionSummary.MaxTurns = %d, want 7", got)
	}

	adminListResp, err := h.client.AdminListSessions(ctxAdmin, &interviewpb.AdminListSessionsRequest{
		UserId: userID,
		Page:   &commonpb.PageRequest{PageSize: 10},
	})
	if err != nil {
		t.Fatalf("AdminListSessions: %v", err)
	}
	if len(adminListResp.GetSessions()) != 1 || adminListResp.GetSessions()[0].GetMaxTurns() != 7 {
		t.Fatalf("AdminListSessions SessionSummary.MaxTurns = %v, want 7", adminListResp.GetSessions())
	}
}

func TestNotOwnedSessionIndistinguishableFromUnknown(t *testing.T) {
	h := newBufconnHarness(t)
	ctxA := h.authCtx(t, "33333333-3333-4333-8333-333333333333", []string{"CANDIDATE"}, time.Now().Add(time.Hour))
	ctxB := h.authCtx(t, "44444444-4444-4444-8444-444444444444", []string{"CANDIDATE"}, time.Now().Add(time.Hour))

	startResp, err := h.client.StartSession(ctxA, &interviewpb.StartSessionRequest{
		CvId: "11111111-1111-4111-8111-111111111111",
		JdId: "22222222-2222-4222-8222-222222222222",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	_, errNotOwned := h.client.GetSession(ctxB, &interviewpb.GetSessionRequest{
		SessionId: startResp.GetSessionId(),
	})
	_, errUnknown := h.client.GetSession(ctxB, &interviewpb.GetSessionRequest{
		SessionId: "99999999-9999-4999-8999-999999999999",
	})

	stNotOwned := status.Convert(errNotOwned)
	stUnknown := status.Convert(errUnknown)
	if stNotOwned.Code() != codes.NotFound || stUnknown.Code() != codes.NotFound {
		t.Fatalf("codes = (%v, %v), want both NotFound", stNotOwned.Code(), stUnknown.Code())
	}
	if stNotOwned.Message() != stUnknown.Message() {
		t.Fatalf("messages differ: notOwned=%q unknown=%q", stNotOwned.Message(), stUnknown.Message())
	}
}
