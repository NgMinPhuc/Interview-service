package domain

import "time"

// Turn records one interaction turn in a session, including the idempotency
// request_id and the exact result returned to the caller so retries with the
// same request_id return the stored outcome without re-invoking AI.
type Turn struct {
	SessionID     string
	TurnNo        int32
	RequestID     string
	Question      *QuestionPrompt
	AnswerText    string
	GuardVerdict  GuardVerdict
	GuardMessage  string
	Grading       *TurnGrading
	NextQuestion  *QuestionPrompt
	SkillScores   []SkillScoreSummary
	SessionStatus SessionStatus
	IsCompleted   bool
	CreatedAt     time.Time
}
