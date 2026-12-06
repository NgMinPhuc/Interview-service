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

// Report holds the structured post-interview evaluation plus its serialized
// protobuf payload (interview.SessionReport) for durable storage.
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
	Payload          []byte
	CreatedAt        time.Time
}

// CollectEvidences flattens all NuggetEvidence items across all skill reports
// for pushing to CV-service via PushSessionEvidence.
func (r Report) CollectEvidences() []NuggetEvidence {
	var out []NuggetEvidence
	for _, sr := range r.Skills {
		out = append(out, sr.Nuggets...)
	}
	return out
}

// Project returns a copy of r filtered to the fields permitted for view (ADR-0007).
func (r Report) Project(view ReportView) Report {
	out := r
	out.Payload = nil
	out.OutOfKBSkills = slices.Clone(r.OutOfKBSkills)
	if out.Disclaimer == "" {
		out.Disclaimer = DefaultReportDisclaimer
	}

	switch view {
	case ReportViewUser:
		out.RecruiterSummary = ""
		out.AdminNotes = ""
		out.Skills = cloneSkillReports(r.Skills, true)
	case ReportViewRecruiter:
		out.UserAdvice = ""
		out.AdminNotes = ""
		out.Skills = cloneSkillReports(r.Skills, false)
	case ReportViewAdmin:
		out.Skills = cloneSkillReports(r.Skills, true)
	default:
		out.RecruiterSummary = ""
		out.AdminNotes = ""
		out.Skills = cloneSkillReports(r.Skills, true)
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
