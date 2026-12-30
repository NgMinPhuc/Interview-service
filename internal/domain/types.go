package domain

// Role defines the authorization role assigned to a caller.
type Role string

const (
	RoleUnspecified Role = ""
	RoleCandidate   Role = "CANDIDATE"
	RoleAdmin       Role = "ADMIN"
	RoleService     Role = "SERVICE"
)

// SessionStatus indicates whether an interview session is active or completed.
type SessionStatus int32

const (
	SessionStatusUnspecified SessionStatus = 0
	SessionStatusActive      SessionStatus = 1
	SessionStatusCompleted   SessionStatus = 2
)

func (s SessionStatus) String() string {
	switch s {
	case SessionStatusActive:
		return "ACTIVE"
	case SessionStatusCompleted:
		return "COMPLETED"
	default:
		return "UNSPECIFIED"
	}
}

// SkillLevel represents the target or required seniority level.
type SkillLevel int32

const (
	SkillLevelUnspecified SkillLevel = 0
	SkillLevelJunior      SkillLevel = 1
	SkillLevelMid         SkillLevel = 2
	SkillLevelSenior      SkillLevel = 3
)

func (l SkillLevel) String() string {
	switch l {
	case SkillLevelJunior:
		return "JUNIOR"
	case SkillLevelMid:
		return "MID"
	case SkillLevelSenior:
		return "SENIOR"
	default:
		return "UNSPECIFIED"
	}
}

// PolicyAction specifies the pedagogical action selected by the AI policy engine.
type PolicyAction int32

const (
	PolicyActionUnspecified PolicyAction = 0
	PolicyActionAdvance     PolicyAction = 1
	PolicyActionProbe       PolicyAction = 2
	PolicyActionDiagnose    PolicyAction = 3
	PolicyActionSwitchSkill PolicyAction = 4
	PolicyActionRepeat      PolicyAction = 5
	PolicyActionEndSession  PolicyAction = 6
)

// GuardVerdict reports the input safety guard classification for a candidate answer.
type GuardVerdict int32

const (
	GuardVerdictUnspecified GuardVerdict = 0
	GuardVerdictPass        GuardVerdict = 1
	GuardVerdictTooShort    GuardVerdict = 2
	GuardVerdictTooLong     GuardVerdict = 3
	GuardVerdictOffTopic    GuardVerdict = 4
	GuardVerdictInjection   GuardVerdict = 5
)

// IsBlocked reports whether the guard rejected the answer (anything other than PASS).
func (v GuardVerdict) IsBlocked() bool {
	return v != GuardVerdictPass
}

// NuggetImportance classifies whether a knowledge nugget is core or supplementary.
type NuggetImportance int32

const (
	NuggetImportanceUnspecified NuggetImportance = 0
	NuggetImportanceCore        NuggetImportance = 1
	NuggetImportanceDetail      NuggetImportance = 2
)

// NuggetLabel indicates the grading verdict for a knowledge nugget.
type NuggetLabel int32

const (
	NuggetLabelUnspecified   NuggetLabel = 0
	NuggetLabelCovered       NuggetLabel = 1
	NuggetLabelPartial       NuggetLabel = 2
	NuggetLabelMissing       NuggetLabel = 3
	NuggetLabelContradicted  NuggetLabel = 4
	NuggetLabelOutOfEvidence NuggetLabel = 5
)

// CvPassageType categorizes a parsed section passage extracted from a CV.
type CvPassageType int32

const (
	CvPassageTypeUnspecified CvPassageType = 0
	CvPassageTypeProject     CvPassageType = 1
	CvPassageTypeExperience  CvPassageType = 2
	CvPassageTypeSummary     CvPassageType = 3
	CvPassageTypeEducation   CvPassageType = 4
	CvPassageTypeOther       CvPassageType = 5
)

// SkillRef identifies a canonical skill in the knowledge base taxonomy.
type SkillRef struct {
	SkillID string `json:"skill_id"`
	Name    string `json:"name"`
}

// ChunkRef references a grounded knowledge base chunk.
type ChunkRef struct {
	ChunkID       string   `json:"chunk_id"`
	DocumentID    string   `json:"document_id"`
	DocumentTitle string   `json:"document_title"`
	HeadingPath   string   `json:"heading_path"`
	Text          string   `json:"text"`
	SkillIDs      []string `json:"skill_ids,omitempty"`
	SourceURL     string   `json:"source_url,omitempty"`
	License       string   `json:"license,omitempty"`
	Attribution   string   `json:"attribution,omitempty"`
}

// SkillScore represents a Bayesian Beta-distribution mastery estimate.
type SkillScore struct {
	Mean    float64 `json:"mean"`
	CILower float64 `json:"ci_lower"`
	CIUpper float64 `json:"ci_upper"`
	Alpha   float64 `json:"alpha"`
	Beta    float64 `json:"beta"`
}

// NuggetEvidence records the grading outcome for a single nugget.
type NuggetEvidence struct {
	SkillID    string           `json:"skill_id"`
	NuggetID   string           `json:"nugget_id"`
	NuggetText string           `json:"nugget_text"`
	Importance NuggetImportance `json:"importance"`
	Label      NuggetLabel      `json:"label"`
	Quote      string           `json:"quote,omitempty"`
	CardID     string           `json:"card_id,omitempty"`
	ChunkIDs   []string         `json:"chunk_ids,omitempty"`
}

// SkillScoreSummary provides a compact view of a skill's current mastery estimate.
type SkillScoreSummary struct {
	SkillID    string     `json:"skill_id"`
	SkillName  string     `json:"skill_name"`
	Score      SkillScore `json:"score"`
	TurnsAsked int32      `json:"turns_asked"`
}

// SkillReport aggregates final mastery score, evidence, and study resources for a skill.
type SkillReport struct {
	SkillID        string           `json:"skill_id"`
	SkillName      string           `json:"skill_name"`
	Score          SkillScore       `json:"score"`
	Nuggets        []NuggetEvidence `json:"nuggets,omitempty"`
	StudyMaterials []ChunkRef       `json:"study_materials,omitempty"`
	TurnsAsked     int32            `json:"turns_asked"`
}

// CvPassage represents an extracted text segment from a CV with its embedding.
type CvPassage struct {
	PassageID string
	Type      CvPassageType
	Text      string
	Embedding []float32
}

// JdSkill represents a skill requirement extracted from a job description.
type JdSkill struct {
	SkillID       string
	RequiredLevel SkillLevel
	Weight        float64
}

// CandidateProfile combines CV and JD analysis outputs for session personalization.
type CandidateProfile struct {
	CVID        string
	JDID        string
	TargetLevel SkillLevel
	CVSkillIDs  []string
	JDSkills    []JdSkill
	GapSkillIDs []string
	CVPassages  []CvPassage
	// JDTitle and JDText are only forwarded to AI, which chooses questions from them.
	JDTitle string
	JDText  string
}

// QuestionPrompt represents a grounded interview question presented to the candidate.
type QuestionPrompt struct {
	QuestionID   string       `json:"question_id"`
	TurnIndex    int32        `json:"turn_index"`
	SkillID      string       `json:"skill_id"`
	SkillName    string       `json:"skill_name"`
	QuestionText string       `json:"question_text"`
	LeadInText   string       `json:"lead_in_text,omitempty"`
	PolicyAction PolicyAction `json:"policy_action"`
	Sources      []ChunkRef   `json:"sources,omitempty"`
	CardID       string       `json:"card_id,omitempty"`
}

// TurnGrading captures the evidence-grounded grading result for a single answer.
type TurnGrading struct {
	TurnIndex        int32            `json:"turn_index"`
	SkillID          string           `json:"skill_id"`
	Nuggets          []NuggetEvidence `json:"nuggets,omitempty"`
	RetrievedSources []ChunkRef       `json:"retrieved_sources,omitempty"`
	UpdatedScore     *SkillScore      `json:"updated_score,omitempty"`
	GuardVerdict     GuardVerdict     `json:"guard_verdict"`
}
