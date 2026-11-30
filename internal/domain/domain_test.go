package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

func TestValidateInputs(t *testing.T) {
	if err := domain.ValidateStartInput("", "jd-1"); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument for empty cv_id, got %v", err)
	}
	if err := domain.ValidateStartInput("cv-1", "  "); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument for empty jd_id, got %v", err)
	}
	if err := domain.ValidateStartInput("cv-1", "jd-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if err := domain.ValidateSubmitInput("s1", "", "hello"); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument for empty request_id, got %v", err)
	}
	if err := domain.ValidateSubmitInput("s1", "r1", strings.Repeat("a", domain.MaxAnswerBytes+1)); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument for oversized answer, got %v", err)
	}
	if err := domain.ValidateSubmitInput("s1", "r1", "good answer"); err != nil {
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
