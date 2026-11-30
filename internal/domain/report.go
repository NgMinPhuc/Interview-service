package domain

import "time"

// Report holds the structured post-interview evaluation plus its serialized
// protobuf payload (interview.SessionReport) for durable storage.
type Report struct {
	SessionID     string
	Status        SessionStatus
	TargetLevel   SkillLevel
	OverallScore  float64
	Skills        []SkillReport
	OutOfKBSkills []SkillRef
	StartedAt     time.Time
	CompletedAt   time.Time
	Payload       []byte
	CreatedAt     time.Time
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
