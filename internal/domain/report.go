package domain

import (
	"slices"
	"time"
)

// ReportView selects the role-scoped projection of a Report.
type ReportView int32

const (
	ReportViewUnspecified ReportView = 0
	ReportViewUser        ReportView = 1
	ReportViewAdmin       ReportView = 2
	ReportViewRecruiter   ReportView = 3
)

// String returns the canonical name stored in report_access_log.view.
func (v ReportView) String() string {
	switch v {
	case ReportViewUser:
		return "USER"
	case ReportViewAdmin:
		return "ADMIN"
	case ReportViewRecruiter:
		return "RECRUITER"
	default:
		return "UNSPECIFIED"
	}
}

// ParseReportView converts a stored view string back to ReportView.
func ParseReportView(s string) ReportView {
	switch s {
	case "USER":
		return ReportViewUser
	case "ADMIN":
		return ReportViewAdmin
	case "RECRUITER":
		return ReportViewRecruiter
	default:
		return ReportViewUnspecified
	}
}

// Valid reports whether v is one of the 3 supported report views.
func (v ReportView) Valid() bool {
	return v == ReportViewUser || v == ReportViewAdmin || v == ReportViewRecruiter
}

// DefaultReportDisclaimer is the mandatory disclaimer per ADR-0007.
const DefaultReportDisclaimer = "AI scores are for practice only and are not a hiring decision."

// ReportAccessLog records an admin read of a session report for auditability.
type ReportAccessLog struct {
	ID        int64
	AdminID   string
	SessionID string
	View      ReportView
	At        time.Time
}

// ReportRecord is the single structured report produced by AI BuildReport
// so Interview-service can project User, Admin, and Recruiter views without
// extra LLM calls (ADR-0007).
type ReportRecord struct {
	SessionID        string
	OverallScore     float64
	JDFitScore       float64
	Skills           []SkillReport
	OutOfKBSkills    []SkillRef
	Strengths        []string
	CVContradictions []string
	TotalTurns       int32
	UserAdvice       string
	RecruiterSummary string
	AdminNotes       string
	Disclaimer       string
	Trace            []string
}

// Report holds the structured post-interview evaluation plus its serialized
// protobuf payload (interview.SessionReport) and optional AI ReportRecord for durable storage.
type Report struct {
	SessionID        string
	Status           SessionStatus
	TargetLevel      SkillLevel
	OverallScore     float64
	Skills           []SkillReport
	OutOfKBSkills    []SkillRef
	StartedAt        time.Time
	CompletedAt      time.Time
	UserAdvice       string
	RecruiterSummary string
	AdminNotes       string
	Disclaimer       string
	Record           *ReportRecord
	Payload          []byte
	RecordPayload    []byte
	CreatedAt        time.Time
}

// CollectEvidences flattens all NuggetEvidence items across all skill reports
// for pushing to CV-service via PushSessionEvidence.
func (r Report) CollectEvidences() []NuggetEvidence {
	skills := r.Skills
	if len(skills) == 0 && r.Record != nil {
		skills = r.Record.Skills
	}
	var out []NuggetEvidence
	for _, sr := range skills {
		out = append(out, sr.Nuggets...)
	}
	return out
}

// Project returns a copy of r filtered to the fields permitted for view (ADR-0007).
// When r.Record is present (AI BuildReportResponse.record), all 3 views are projected
// from r.Record; legacy reports without r.Record fall back to r's top-level fields.
func (r Report) Project(view ReportView) Report {
	out := r
	out.Payload = nil
	out.Record = nil
	out.RecordPayload = nil

	skills := r.Skills
	outOfKB := r.OutOfKBSkills
	if r.Record != nil {
		rec := r.Record
		out.OverallScore = rec.OverallScore
		skills = rec.Skills
		if len(rec.OutOfKBSkills) > 0 {
			outOfKB = rec.OutOfKBSkills
		}
		out.UserAdvice = rec.UserAdvice
		out.RecruiterSummary = rec.RecruiterSummary
		out.AdminNotes = rec.AdminNotes
		out.Disclaimer = rec.Disclaimer
	}
	out.OutOfKBSkills = slices.Clone(outOfKB)
	if out.Disclaimer == "" {
		out.Disclaimer = DefaultReportDisclaimer
	}

	switch view {
	case ReportViewUser:
		out.RecruiterSummary = ""
		out.AdminNotes = ""
		out.Skills = cloneSkillReports(skills, true)
	case ReportViewRecruiter:
		out.UserAdvice = ""
		out.AdminNotes = ""
		out.Skills = cloneSkillReports(skills, false)
	case ReportViewAdmin:
		out.Skills = cloneSkillReports(skills, true)
	default:
		out.RecruiterSummary = ""
		out.AdminNotes = ""
		out.Skills = cloneSkillReports(skills, true)
	}
	return out
}

func cloneSkillReports(in []SkillReport, includeDetails bool) []SkillReport {
	if len(in) == 0 {
		return nil
	}
	out := make([]SkillReport, len(in))
	for i, sr := range in {
		cp := SkillReport{
			SkillID:    sr.SkillID,
			SkillName:  sr.SkillName,
			Score:      sr.Score,
			TurnsAsked: sr.TurnsAsked,
		}
		if includeDetails {
			cp.Nuggets = slices.Clone(sr.Nuggets)
			cp.StudyMaterials = slices.Clone(sr.StudyMaterials)
		}
		out[i] = cp
	}
	return out
}
