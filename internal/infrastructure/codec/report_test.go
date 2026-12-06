package codec_test

import (
	"reflect"
	"testing"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/codec"
)

func TestProtoReportCodec_ReportRecordRoundTrip(t *testing.T) {
	c := codec.ProtoReportCodec{}
	in := domain.ReportRecord{
		SessionID:    "sess-42",
		OverallScore: 0.82,
		JDFitScore:   0.77,
		Skills: []domain.SkillReport{{
			SkillID:   "go-concurrency",
			SkillName: "Go Concurrency",
			Score:     domain.SkillScore{Mean: 0.82, CILower: 0.7, CIUpper: 0.94, Alpha: 4.1, Beta: 0.9},
			Nuggets: []domain.NuggetEvidence{{
				SkillID:    "go-concurrency",
				NuggetID:   "n-1",
				NuggetText: "GMP scheduler",
				Importance: domain.NuggetImportanceCore,
				Label:      domain.NuggetLabelCovered,
				Quote:      "G M P work stealing",
				CardID:     "card-1",
				ChunkIDs:   []string{"ch-1"},
			}},
			StudyMaterials: []domain.ChunkRef{{
				ChunkID:       "ch-1",
				DocumentID:    "doc-1",
				DocumentTitle: "Go Runtime",
			}},
			TurnsAsked: 2,
		}},
		OutOfKBSkills:    []domain.SkillRef{{SkillID: "rust", Name: "Rust"}},
		Strengths:        []string{"Clear explanation of concurrency"},
		CVContradictions: []string{"Claimed 5y Kubernetes but missed pod lifecycle"},
		TotalTurns:       4,
		UserAdvice:       "Deepen Kubernetes troubleshooting.",
		RecruiterSummary: "Strong Go backend fundamentals; moderate infra depth.",
		AdminNotes:       "All 4 turns passed guardrails.",
		Disclaimer:       domain.DefaultReportDisclaimer,
		Trace:            []string{"step-1", "step-2"},
	}

	raw, err := c.MarshalReportRecord(in)
	if err != nil {
		t.Fatalf("MarshalReportRecord: %v", err)
	}
	got, err := c.UnmarshalReportRecord(raw)
	if err != nil {
		t.Fatalf("UnmarshalReportRecord: %v", err)
	}
	if !reflect.DeepEqual(got, in) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got, in)
	}
}
