package domain

import (
	"slices"
	"strings"
	"time"
)

const (
	MaxAnswerBytes = 32 * 1024 // 32 KB upper bound on answer_text
)

// Session is the aggregate root for an adaptive technical interview session.
// State is an opaque serialized ai.SessionState protobuf blob; Interview-service
// persists it verbatim and guards concurrent mutations via optimistic locking on
// StateVersion.
type Session struct {
	ID              string
	UserID          string
	CVID            string
	JDID            string
	TargetLevel     SkillLevel
	Status          SessionStatus
	State           []byte
	StateVersion    int64
	SchemaVersion   uint32
	TurnCount       int32
	MaxTurns        int32
	OverallScore    float64
	EvidencePending bool
	// Evidence retry bookkeeping: attempts made, earliest next attempt (nil = now),
	// and whether the push was abandoned (permanent error or attempts exhausted).
	EvidenceAttempts int
	EvidenceNextAt   *time.Time
	EvidenceFailed   bool
	CurrentQuestion  *QuestionPrompt
	SkillScores      []SkillScoreSummary
	OutOfKBSkills    []SkillRef
	AskedCardIDs     []string
	StartedAt        time.Time
	CompletedAt      *time.Time
}

// NewSession constructs an initial ACTIVE session after AI InitSession succeeds.
func NewSession(
	id, userID string,
	profile CandidateProfile,
	stateBytes []byte,
	schemaVersion uint32,
	firstQuestion *QuestionPrompt,
	initialScores []SkillScoreSummary,
	outOfKB []SkillRef,
	askedCardIDs []string,
	startedAt time.Time,
) Session {
	return Session{
		ID:              id,
		UserID:          userID,
		CVID:            profile.CVID,
		JDID:            profile.JDID,
		TargetLevel:     profile.TargetLevel,
		Status:          SessionStatusActive,
		State:           slices.Clone(stateBytes),
		StateVersion:    1,
		SchemaVersion:   schemaVersion,
		TurnCount:       0,
		CurrentQuestion: firstQuestion,
		SkillScores:     slices.Clone(initialScores),
		OutOfKBSkills:   slices.Clone(outOfKB),
		AskedCardIDs:    dedupeStrings(askedCardIDs),
		StartedAt:       startedAt.UTC(),
	}
}

// IsActive reports whether the session is currently accepting answers.
func (s Session) IsActive() bool { return s.Status == SessionStatusActive }

// IsCompleted reports whether the session has finished.
func (s Session) IsCompleted() bool { return s.Status == SessionStatusCompleted }

// OwnedBy reports whether userID is the owner of the session.
func (s Session) OwnedBy(userID string) bool { return userID != "" && s.UserID == userID }

// MaxTurnLimit is the upper bound for client-requested StartSession.turn_limit.
const MaxTurnLimit int32 = 30

// ValidateNoNUL rejects strings containing NUL bytes (which PostgreSQL UTF-8 text rejects).
func ValidateNoNUL(field, value string) error {
	if strings.IndexByte(value, 0) >= 0 {
		return Invalid(field, "must not contain NUL bytes")
	}
	return nil
}

// ValidateID validates that id is a non-empty canonical UUID (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx).
func ValidateID(field, id string) error {
	if err := ValidateNoNUL(field, id); err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return Invalid(field, "must not be empty")
	}
	if !isUUID(id) {
		return Invalid(field, "must be a valid UUID")
	}
	return nil
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// ValidateStartInput validates required inputs for StartSession.
func ValidateStartInput(cvID, jdID string) error {
	if err := ValidateID("cv_id", cvID); err != nil {
		return err
	}
	if err := ValidateID("jd_id", jdID); err != nil {
		return err
	}
	return nil
}

// ValidateTurnLimit validates the optional turn_limit for StartSession (0 = default).
func ValidateTurnLimit(turnLimit int32) error {
	if turnLimit < 0 || turnLimit > MaxTurnLimit {
		return Invalid("turn_limit", "must be between 0 and 30")
	}
	return nil
}

// ValidateSubmitInput validates required inputs for SubmitAnswer.
func ValidateSubmitInput(sessionID, requestID, answerText string) error {
	if err := ValidateID("session_id", sessionID); err != nil {
		return err
	}
	if err := ValidateNoNUL("request_id", requestID); err != nil {
		return err
	}
	if strings.TrimSpace(requestID) == "" {
		return Invalid("request_id", "must not be empty")
	}
	if err := ValidateNoNUL("answer_text", answerText); err != nil {
		return err
	}
	if strings.TrimSpace(answerText) == "" {
		return Invalid("answer_text", "must not be empty")
	}
	if len(answerText) > MaxAnswerBytes {
		return Invalid("answer_text", "exceeds maximum length")
	}
	return nil
}

// MergeAskedCardIDs returns a deduplicated slice combining existing and added card IDs.
func MergeAskedCardIDs(existing, added []string) []string {
	return dedupeStrings(append(slices.Clone(existing), added...))
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
