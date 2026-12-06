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
	started, err := svc.StartSession(ctx, application.StartSessionInput{CVID: "cv-1", JDID: "jd-1"})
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
	sessID := seedCompletedSessionWithReport(t, svc, repo, clk, "cand-1")

	// Regular candidate is denied.
	if _, err := svc.AdminListSessions(userCtx("cand-1"), application.AdminListSessionsInput{UserID: "cand-1"}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for CANDIDATE, got %v", err)
	}
	// SERVICE role is also denied (ADMIN only).
	if _, err := svc.AdminListSessions(userCtx("svc-1", domain.RoleService), application.AdminListSessionsInput{UserID: "cand-1"}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for SERVICE, got %v", err)
	}
	// Empty user_id is invalid.
	if _, err := svc.AdminListSessions(userCtx("admin-1", domain.RoleAdmin), application.AdminListSessionsInput{UserID: ""}); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty user_id, got %v", err)
	}

	// Admin lists cand-1's sessions.
	res, err := svc.AdminListSessions(userCtx("admin-1", domain.RoleAdmin), application.AdminListSessionsInput{UserID: "cand-1"})
	if err != nil {
		t.Fatalf("AdminListSessions: %v", err)
	}
	if len(res.Sessions) != 1 || res.Sessions[0].ID != sessID {
		t.Fatalf("expected [%s], got %+v", sessID, res.Sessions)
	}
}

func TestAdminGetReport_ViewsAndAuditLog(t *testing.T) {
	svc, repo, _, _, clk := newTestService(t)
	sessID := seedCompletedSessionWithReport(t, svc, repo, clk, "cand-1")

	// Non-admin is denied.
	if _, err := svc.AdminGetReport(userCtx("cand-1"), application.AdminGetReportInput{
		SessionID: sessID,
		View:      domain.ReportViewUser,
	}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for CANDIDATE, got %v", err)
	}

	// Existing GetReport is NOT relaxed for ADMIN.
	if _, err := svc.GetReport(userCtx("admin-1", domain.RoleAdmin), sessID); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected GetReport to deny non-owner ADMIN, got %v", err)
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
