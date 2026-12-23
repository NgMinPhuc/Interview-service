package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

func TestValidateInputs(t *testing.T) {
	const (
		validCV   = "11111111-1111-4111-8111-111111111111"
		validJD   = "22222222-2222-4222-8222-222222222222"
		validSess = "33333333-3333-4333-8333-333333333333"
	)
	if err := domain.ValidateStartInput("", validJD); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument for empty cv_id, got %v", err)
	}
	if err := domain.ValidateStartInput(validCV, "  "); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument for empty jd_id, got %v", err)
	}
	if err := domain.ValidateStartInput("not-a-uuid", validJD); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument for non-UUID cv_id, got %v", err)
	}
	if err := domain.ValidateStartInput(validCV, validJD); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if err := domain.ValidateSubmitInput(validSess, "", "hello"); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument for empty request_id, got %v", err)
	}
	if err := domain.ValidateSubmitInput(validSess, "r1", strings.Repeat("a", domain.MaxAnswerBytes+1)); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument for oversized answer, got %v", err)
	}
	if err := domain.ValidateSubmitInput(validSess, "r1", "hello\x00world"); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument for NUL in answer_text, got %v", err)
	}
	if err := domain.ValidateSubmitInput(validSess, "r1", "good answer"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSessionHelpers(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s := domain.NewSession(
		"sess-1", "user-1",
		domain.CandidateProfile{CVID: "cv-1", JDID: "jd-1", TargetLevel: domain.SkillLevelMid},
		[]byte("blob"), 1,
		&domain.QuestionPrompt{QuestionID: "q-1", CardID: "card-1"},
		nil, nil, []string{"card-1", "card-1", "card-2"}, now,
	)
	if !s.IsActive() || s.IsCompleted() {
		t.Fatalf("expected active session")
	}
	if !s.OwnedBy("user-1") || s.OwnedBy("user-2") {
		t.Fatalf("unexpected ownership check")
	}
	if len(s.AskedCardIDs) != 2 {
		t.Fatalf("expected 2 deduped asked cards, got %v", s.AskedCardIDs)
	}
	merged := domain.MergeAskedCardIDs(s.AskedCardIDs, []string{"card-2", "card-3"})
	if len(merged) != 3 {
		t.Fatalf("expected 3 merged cards, got %v", merged)
	}
}

func TestGuardVerdictAndReportEvidences(t *testing.T) {
	if domain.GuardVerdictPass.IsBlocked() {
		t.Fatalf("PASS should not be blocked")
	}
	for _, v := range []domain.GuardVerdict{domain.GuardVerdictTooShort, domain.GuardVerdictInjection, domain.GuardVerdictOffTopic} {
		if !v.IsBlocked() {
			t.Fatalf("verdict %v should be blocked", v)
		}
	}
	rep := domain.Report{
		Skills: []domain.SkillReport{
			{SkillID: "s1", Nuggets: []domain.NuggetEvidence{{NuggetID: "n1"}}},
			{SkillID: "s2", Nuggets: []domain.NuggetEvidence{{NuggetID: "n2"}, {NuggetID: "n3"}}},
		},
	}
	if got := len(rep.CollectEvidences()); got != 3 {
		t.Fatalf("expected 3 evidences, got %d", got)
	}
}

func TestReportProject_FromRecordAndLegacy(t *testing.T) {
	rec := &domain.ReportRecord{
		SessionID:    "sess-rec",
		OverallScore: 0.91,
		JDFitScore:   0.85,
		Skills: []domain.SkillReport{{
			SkillID:   "sk-record",
			SkillName: "Record Skill",
			Score:     domain.SkillScore{Mean: 0.91},
			Nuggets: []domain.NuggetEvidence{{
				SkillID:  "sk-record",
				NuggetID: "n-rec",
				Quote:    "candidate raw quote",
			}},
			StudyMaterials: []domain.ChunkRef{{ChunkID: "ch-rec"}},
			TurnsAsked:     3,
		}},
		OutOfKBSkills:    []domain.SkillRef{{SkillID: "sk-oob", Name: "OOB"}},
		UserAdvice:       "Record user advice",
		RecruiterSummary: "Record recruiter summary",
		AdminNotes:       "Record admin notes",
		Disclaimer:       "Record disclaimer",
	}
	repWithRecord := domain.Report{
		SessionID:        "sess-rec",
		OverallScore:     0.10, // legacy value intentionally different
		Skills:           []domain.SkillReport{{SkillID: "sk-legacy"}},
		UserAdvice:       "Legacy user advice",
		RecruiterSummary: "Legacy recruiter summary",
		AdminNotes:       "Legacy admin notes",
		Record:           rec,
		Payload:          []byte("raw"),
		RecordPayload:    []byte("raw-rec"),
	}

	u := repWithRecord.Project(domain.ReportViewUser)
	if u.OverallScore != 0.91 || u.UserAdvice != "Record user advice" || u.Disclaimer != "Record disclaimer" {
		t.Fatalf("USER view did not project from record: %+v", u)
	}
	if u.RecruiterSummary != "" || u.AdminNotes != "" || u.Record != nil || u.Payload != nil || u.RecordPayload != nil {
		t.Fatalf("USER view leaked restricted/internal fields: %+v", u)
	}
	if len(u.Skills) != 1 || u.Skills[0].SkillID != "sk-record" || len(u.Skills[0].Nuggets) != 1 || len(u.Skills[0].StudyMaterials) != 1 {
		t.Fatalf("USER view skills mismatch: %+v", u.Skills)
	}

	r := repWithRecord.Project(domain.ReportViewRecruiter)
	if r.OverallScore != 0.91 || r.RecruiterSummary != "Record recruiter summary" || r.Disclaimer != "Record disclaimer" {
		t.Fatalf("RECRUITER view did not project from record: %+v", r)
	}
	if r.UserAdvice != "" || r.AdminNotes != "" {
		t.Fatalf("RECRUITER view leaked restricted fields: %+v", r)
	}
	if len(r.Skills) != 1 || r.Skills[0].SkillID != "sk-record" || len(r.Skills[0].Nuggets) != 0 || len(r.Skills[0].StudyMaterials) != 0 {
		t.Fatalf("RECRUITER view leaked skill details: %+v", r.Skills)
	}

	a := repWithRecord.Project(domain.ReportViewAdmin)
	if a.UserAdvice != "Record user advice" || a.RecruiterSummary != "Record recruiter summary" || a.AdminNotes != "Record admin notes" {
		t.Fatalf("ADMIN view missing record narratives: %+v", a)
	}
	if len(a.Skills) != 1 || len(a.Skills[0].Nuggets) != 1 || len(a.Skills[0].StudyMaterials) != 1 {
		t.Fatalf("ADMIN view stripped skill details: %+v", a.Skills)
	}

	// Legacy report without Record must still project cleanly.
	legacy := domain.Report{
		SessionID:        "sess-legacy",
		OverallScore:     0.65,
		Skills:           []domain.SkillReport{{SkillID: "sk-legacy", Nuggets: []domain.NuggetEvidence{{NuggetID: "n1"}}}},
		UserAdvice:       "Legacy advice",
		RecruiterSummary: "Legacy recruiter",
		AdminNotes:       "Legacy admin",
	}
	lu := legacy.Project(domain.ReportViewUser)
	if lu.UserAdvice != "Legacy advice" || lu.RecruiterSummary != "" || lu.AdminNotes != "" || lu.Disclaimer != domain.DefaultReportDisclaimer {
		t.Fatalf("legacy USER view mismatch: %+v", lu)
	}
	lr := legacy.Project(domain.ReportViewRecruiter)
	if lr.RecruiterSummary != "Legacy recruiter" || lr.UserAdvice != "" || lr.AdminNotes != "" || len(lr.Skills[0].Nuggets) != 0 {
		t.Fatalf("legacy RECRUITER view mismatch: %+v", lr)
	}
}
