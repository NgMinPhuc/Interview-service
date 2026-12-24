package application_test

import (
	"errors"
	"testing"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/memory"
)

func seedCompletedSessionWithReport(t *testing.T, svc *application.Service, repo *memory.Repo, clk *fixedClock, userID string) string {
	t.Helper()
	ctx := userCtx(userID)
	started, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := started.Session.ID
	if _, err := svc.EndSession(ctx, application.EndSessionInput{SessionID: sessID, Reason: "done"}); err != nil {
		t.Fatalf("EndSession: %v", err)
	}

	// Enrich stored report with all 3 role-specific narrative fields so projection tests
	// verify every field that must be kept or stripped per ADR-0007.
	sess, err := repo.GetSession(ctx, sessID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	rep, err := repo.GetReport(ctx, sessID)
	if err != nil {
		t.Fatalf("GetReport: %v", err)
	}
	rep.UserAdvice = "Practice distributed transactions."
	rep.RecruiterSummary = "Strong backend fundamentals."
	rep.AdminNotes = "Internal QA trace note."
	if len(rep.Skills) == 0 {
		rep.Skills = []domain.SkillReport{{
			SkillID:   "sk-go",
			SkillName: "Go",
			Score:     domain.SkillScore{Mean: 0.8},
			Nuggets: []domain.NuggetEvidence{{
				SkillID:    "sk-go",
				NuggetID:   "n-1",
				NuggetText: "Goroutine scheduling",
				Quote:      "Candidate raw answer quote",
			}},
			StudyMaterials: []domain.ChunkRef{{
				ChunkID:       "ch-1",
				DocumentTitle: "Go Concurrency",
			}},
			TurnsAsked: 2,
		}}
	} else {
		if len(rep.Skills[0].Nuggets) == 0 {
			rep.Skills[0].Nuggets = []domain.NuggetEvidence{{
				SkillID:    rep.Skills[0].SkillID,
				NuggetID:   "n-1",
				NuggetText: "Core concept",
				Quote:      "Candidate raw answer quote",
			}}
		}
		if len(rep.Skills[0].StudyMaterials) == 0 {
			rep.Skills[0].StudyMaterials = []domain.ChunkRef{{
				ChunkID:       "ch-1",
				DocumentTitle: "Study Doc",
			}}
		}
	}
	if err := repo.CompleteSessionWithReport(ctx, sess.StateVersion, sess, rep); err != nil {
		t.Fatalf("CompleteSessionWithReport: %v", err)
	}
	clk.t = clk.t.Add(time.Minute)
	return sessID
}

func TestAdminListSessions_PermissionsAndListing(t *testing.T) {
	svc, repo, _, _, clk := newTestService(t)
	sessID := seedCompletedSessionWithReport(t, svc, repo, clk, "33333333-3333-4333-8333-333333333333")

	// Regular candidate is denied.
	if _, err := svc.AdminListSessions(userCtx("33333333-3333-4333-8333-333333333333"), application.AdminListSessionsInput{UserID: "33333333-3333-4333-8333-333333333333"}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for CANDIDATE, got %v", err)
	}
	// SERVICE role is also denied (ADMIN only).
	if _, err := svc.AdminListSessions(userCtx("svc-1", domain.RoleService), application.AdminListSessionsInput{UserID: "33333333-3333-4333-8333-333333333333"}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for SERVICE, got %v", err)
	}
	// Empty user_id is invalid.
	if _, err := svc.AdminListSessions(userCtx("admin-1", domain.RoleAdmin), application.AdminListSessionsInput{UserID: ""}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty user_id, got %v", err)
	}

	// Admin lists cand-1's sessions.
	res, err := svc.AdminListSessions(userCtx("admin-1", domain.RoleAdmin), application.AdminListSessionsInput{UserID: "33333333-3333-4333-8333-333333333333"})
	if err != nil {
		t.Fatalf("AdminListSessions: %v", err)
	}
	if len(res.Sessions) != 1 || res.Sessions[0].ID != sessID {
		t.Fatalf("expected [%s], got %+v", sessID, res.Sessions)
	}
}

func TestAdminGetReport_ViewsAndAuditLog(t *testing.T) {
	svc, repo, _, _, clk := newTestService(t)
	sessID := seedCompletedSessionWithReport(t, svc, repo, clk, "33333333-3333-4333-8333-333333333333")

	// Non-admin is denied.
	if _, err := svc.AdminGetReport(userCtx("33333333-3333-4333-8333-333333333333"), application.AdminGetReportInput{
		SessionID: sessID,
		View:      domain.ReportViewUser,
	}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for CANDIDATE, got %v", err)
	}

	// Existing GetReport is NOT relaxed for ADMIN (indistinguishable from unknown session).
	if _, err := svc.GetReport(userCtx("admin-1", domain.RoleAdmin), sessID); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Fatalf("expected GetReport to return ErrSessionNotFound for non-owner ADMIN, got %v", err)
	}

	// Invalid view rejected.
	adminCtx := userCtx("admin-1", domain.RoleAdmin)
	if _, err := svc.AdminGetReport(adminCtx, application.AdminGetReportInput{
		SessionID: sessID,
		View:      domain.ReportViewUnspecified,
	}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for unspecified view, got %v", err)
	}

	// 1. USER view: keeps UserAdvice, Nuggets, StudyMaterials, Disclaimer; strips RecruiterSummary & AdminNotes.
	userRes, err := svc.AdminGetReport(adminCtx, application.AdminGetReportInput{
		SessionID: sessID,
		View:      domain.ReportViewUser,
	})
	if err != nil {
		t.Fatalf("AdminGetReport(USER): %v", err)
	}
	if userRes.Report.UserAdvice == "" {
		t.Errorf("USER view missing UserAdvice")
	}
	if userRes.Report.RecruiterSummary != "" || userRes.Report.AdminNotes != "" {
		t.Errorf("USER view leaked restricted fields: recruiter=%q admin=%q", userRes.Report.RecruiterSummary, userRes.Report.AdminNotes)
	}
	if userRes.Report.Disclaimer == "" {
		t.Errorf("USER view missing mandatory disclaimer")
	}
	if len(userRes.Report.Skills[0].Nuggets) == 0 || len(userRes.Report.Skills[0].StudyMaterials) == 0 {
		t.Errorf("USER view stripped nuggets or study_materials")
	}

	// 2. RECRUITER view: keeps RecruiterSummary, Skill scores, Disclaimer; strips UserAdvice, AdminNotes, Nuggets, StudyMaterials.
	clk.t = clk.t.Add(time.Second)
	recRes, err := svc.AdminGetReport(adminCtx, application.AdminGetReportInput{
		SessionID: sessID,
		View:      domain.ReportViewRecruiter,
	})
	if err != nil {
		t.Fatalf("AdminGetReport(RECRUITER): %v", err)
	}
	if recRes.Report.RecruiterSummary == "" {
		t.Errorf("RECRUITER view missing RecruiterSummary")
	}
	if recRes.Report.UserAdvice != "" || recRes.Report.AdminNotes != "" {
		t.Errorf("RECRUITER view leaked restricted fields: user=%q admin=%q", recRes.Report.UserAdvice, recRes.Report.AdminNotes)
	}
	if recRes.Report.Disclaimer == "" {
		t.Errorf("RECRUITER view missing mandatory disclaimer")
	}
	if len(recRes.Report.Skills[0].Nuggets) != 0 || len(recRes.Report.Skills[0].StudyMaterials) != 0 {
		t.Errorf("RECRUITER view leaked nuggets (%d) or study_materials (%d)", len(recRes.Report.Skills[0].Nuggets), len(recRes.Report.Skills[0].StudyMaterials))
	}

	// 3. ADMIN view: sees all 3 narratives + nuggets + study_materials + disclaimer.
	clk.t = clk.t.Add(time.Second)
	admRes, err := svc.AdminGetReport(adminCtx, application.AdminGetReportInput{
		SessionID: sessID,
		View:      domain.ReportViewAdmin,
	})
	if err != nil {
		t.Fatalf("AdminGetReport(ADMIN): %v", err)
	}
	if admRes.Report.UserAdvice == "" || admRes.Report.RecruiterSummary == "" || admRes.Report.AdminNotes == "" || admRes.Report.Disclaimer == "" {
		t.Errorf("ADMIN view missing fields: %+v", admRes.Report)
	}
	if len(admRes.Report.Skills[0].Nuggets) == 0 || len(admRes.Report.Skills[0].StudyMaterials) == 0 {
		t.Errorf("ADMIN view stripped nuggets or study_materials")
	}

	// Audit log must have 3 entries (newest first: ADMIN, RECRUITER, USER).
	logs, err := repo.ListReportAccessLogs(adminCtx, sessID)
	if err != nil {
		t.Fatalf("ListReportAccessLogs: %v", err)
	}
	if len(logs) != 3 {
		t.Fatalf("expected 3 audit log entries, got %d", len(logs))
	}
	wantViews := []domain.ReportView{domain.ReportViewAdmin, domain.ReportViewRecruiter, domain.ReportViewUser}
	for i, want := range wantViews {
		if logs[i].AdminID != "admin-1" || logs[i].SessionID != sessID || logs[i].View != want {
			t.Errorf("log[%d] = %+v, want admin-1/%s/%s", i, logs[i], sessID, want)
		}
	}
}

func TestReportRecord_GetReportAndAdminGetReportAndLegacyFallback(t *testing.T) {
	svc, repo, _, _, clk := newTestService(t)
	candCtx := userCtx("cand-rec")
	adminCtx := userCtx("admin-1", domain.RoleAdmin)

	started, err := svc.StartSession(candCtx, application.StartSessionInput{CVID: "11111111-1111-4111-8111-111111111111", JDID: "22222222-2222-4222-8222-222222222222"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sessID := started.Session.ID
	endRep, err := svc.EndSession(candCtx, application.EndSessionInput{SessionID: sessID, Reason: "done"})
	if err != nil {
		t.Fatalf("EndSession: %v", err)
	}
	// EndSession returns USER view: has UserAdvice & Disclaimer, never leaks RecruiterSummary/AdminNotes.
	if endRep.UserAdvice == "" || endRep.Disclaimer == "" {
		t.Fatalf("EndSession missing USER view fields: %+v", endRep)
	}
	if endRep.RecruiterSummary != "" || endRep.AdminNotes != "" {
		t.Fatalf("EndSession leaked restricted fields: recruiter=%q admin=%q", endRep.RecruiterSummary, endRep.AdminNotes)
	}

	// Stored report must have persisted BuildReportResponse.record.
	stored, err := repo.GetReport(candCtx, sessID)
	if err != nil {
		t.Fatalf("repo.GetReport: %v", err)
	}
	if stored.Record == nil {
		t.Fatalf("expected stored report.Record to be persisted from BuildReportResponse.record")
	}

	// Candidate GetReport projects USER view from Record.
	gotUser, err := svc.GetReport(candCtx, sessID)
	if err != nil {
		t.Fatalf("GetReport: %v", err)
	}
	if gotUser.UserAdvice != stored.Record.UserAdvice || gotUser.RecruiterSummary != "" || gotUser.AdminNotes != "" {
		t.Fatalf("GetReport USER projection mismatch: %+v", gotUser)
	}

	// AdminGetReport projects RECRUITER and ADMIN views from Record.
	recView, err := svc.AdminGetReport(adminCtx, application.AdminGetReportInput{SessionID: sessID, View: domain.ReportViewRecruiter})
	if err != nil {
		t.Fatalf("AdminGetReport(RECRUITER): %v", err)
	}
	if recView.Report.RecruiterSummary != stored.Record.RecruiterSummary || recView.Report.UserAdvice != "" || recView.Report.AdminNotes != "" {
		t.Fatalf("AdminGetReport(RECRUITER) mismatch: %+v", recView.Report)
	}
	admView, err := svc.AdminGetReport(adminCtx, application.AdminGetReportInput{SessionID: sessID, View: domain.ReportViewAdmin})
	if err != nil {
		t.Fatalf("AdminGetReport(ADMIN): %v", err)
	}
	if admView.Report.AdminNotes != stored.Record.AdminNotes || admView.Report.UserAdvice != stored.Record.UserAdvice || admView.Report.RecruiterSummary != stored.Record.RecruiterSummary {
		t.Fatalf("AdminGetReport(ADMIN) mismatch: %+v", admView.Report)
	}

	// Legacy session without Record (Record == nil) stays backward-compatible.
	clk.t = clk.t.Add(time.Minute)
	sess, err := repo.GetSession(candCtx, sessID)
	if err != nil {
		t.Fatalf("repo.GetSession: %v", err)
	}
	stored.Record = nil
	stored.RecordPayload = nil
	stored.UserAdvice = "Legacy user advice"
	stored.RecruiterSummary = "Legacy recruiter summary"
	stored.AdminNotes = "Legacy admin notes"
	if err := repo.CompleteSessionWithReport(candCtx, sess.StateVersion, sess, stored); err != nil {
		t.Fatalf("CompleteSessionWithReport legacy: %v", err)
	}
	legacyUser, err := svc.GetReport(candCtx, sessID)
	if err != nil {
		t.Fatalf("GetReport legacy: %v", err)
	}
	if legacyUser.UserAdvice != "Legacy user advice" || legacyUser.RecruiterSummary != "" || legacyUser.AdminNotes != "" {
		t.Fatalf("legacy GetReport mismatch: %+v", legacyUser)
	}
	legacyRec, err := svc.AdminGetReport(adminCtx, application.AdminGetReportInput{SessionID: sessID, View: domain.ReportViewRecruiter})
	if err != nil {
		t.Fatalf("AdminGetReport legacy RECRUITER: %v", err)
	}
	if legacyRec.Report.RecruiterSummary != "Legacy recruiter summary" || legacyRec.Report.UserAdvice != "" || legacyRec.Report.AdminNotes != "" {
		t.Fatalf("legacy AdminGetReport(RECRUITER) mismatch: %+v", legacyRec.Report)
	}
}
