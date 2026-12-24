package application

import (
	"context"
	"fmt"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// SubmitAnswerInput holds the request fields for SubmitAnswer.
type SubmitAnswerInput struct {
	SessionID  string
	RequestID  string
	AnswerText string
}

// SubmitAnswerResult is returned by SubmitAnswer.
type SubmitAnswerResult struct {
	SessionID    string
	Status       domain.SessionStatus
	GuardVerdict domain.GuardVerdict
	Grading      *domain.TurnGrading
	NextQuestion *domain.QuestionPrompt
	SkillScores  []domain.SkillScoreSummary
	IsCompleted  bool
}

// SubmitAnswer evaluates a candidate answer via AI ConductTurn with a deadline.
// Retrying with the same request_id returns the stored turn outcome without
// re-invoking AI. On AI error/timeout, session state is left unchanged. If the
// guard blocks the answer with REPEAT (or unspecified) action, the turn is
// recorded without incrementing turn_count; other policy actions on a blocked
// turn count as a turn, matching the AI policy. When AI signals
// session_finished, EndSession is executed automatically.
func (s *Service) SubmitAnswer(ctx context.Context, in SubmitAnswerInput) (SubmitAnswerResult, error) {
	if _, err := requirePrincipal(ctx); err != nil {
		return SubmitAnswerResult{}, err
	}
	if err := domain.ValidateSubmitInput(in.SessionID, in.RequestID, in.AnswerText); err != nil {
		return SubmitAnswerResult{}, err
	}

	release, err := s.sessionLocks.acquire(ctx, in.SessionID)
	if err != nil {
		return SubmitAnswerResult{}, err
	}
	defer release()

	sess, _, err := s.loadOwnedSession(ctx, in.SessionID)
	if err != nil {
		return SubmitAnswerResult{}, err
	}

	// Idempotency: if this request_id was already processed, return the stored result.
	// If the final turn previously failed during auto-EndSession (e.g. transient
	// BuildReport error), retry finalization now so the session does not stay stranded ACTIVE.
	if existing, found, err := s.repo.GetTurnByRequestID(ctx, sess.ID, in.RequestID); err != nil {
		return SubmitAnswerResult{}, fmt.Errorf("lookup turn by request_id: %w", err)
	} else if found {
		if existing.IsCompleted && sess.IsActive() {
			if _, err := s.finalizeSession(ctx, sess); err != nil {
				s.log.WarnContext(ctx, "auto end session retry after idempotent hit failed", "session_id", sess.ID, "error", err)
				return SubmitAnswerResult{}, fmt.Errorf("auto end session: %w", err)
			}
		}
		return SubmitAnswerResult{
			SessionID:    sess.ID,
			Status:       existing.SessionStatus,
			GuardVerdict: existing.GuardVerdict,
			Grading:      existing.Grading,
			NextQuestion: existing.NextQuestion,
			SkillScores:  existing.SkillScores,
			IsCompleted:  existing.IsCompleted,
		}, nil
	}

	if !sess.IsActive() {
		return SubmitAnswerResult{}, fmt.Errorf("session %s: %w", sess.ID, domain.ErrSessionCompleted)
	}
	if sess.CurrentQuestion == nil {
		// Final turn was already persisted, but auto-finalization failed previously.
		// Finalize now instead of calling AI ConductTurn again on a finished state.
		if _, err := s.finalizeSession(ctx, sess); err != nil {
			s.log.WarnContext(ctx, "auto end session recovery failed", "session_id", sess.ID, "error", err)
			return SubmitAnswerResult{}, fmt.Errorf("auto end session: %w", err)
		}
		return SubmitAnswerResult{}, fmt.Errorf("session %s: %w", sess.ID, domain.ErrSessionCompleted)
	}

	aiCtx, cancelAI := context.WithTimeout(ctx, s.opt.TurnTimeout)
	defer cancelAI()
	aiResp, err := s.ai.ConductTurn(aiCtx, AIConductTurnReq{
		RequestID:  in.RequestID,
		State:      sess.State,
		AnswerText: in.AnswerText,
	})
	if err != nil {
		// Leave session state untouched so the client can safely retry.
		return SubmitAnswerResult{}, fmt.Errorf("ai conduct turn: %w", err)
	}

	now := s.clock.Now().UTC()
	expectedVersion := sess.StateVersion

	if aiResp.NextQuestion != nil && aiResp.NextQuestion.QuestionID == "" {
		aiResp.NextQuestion.QuestionID = s.ids.NewID()
	}

	// Update session fields.
	sess.State = aiResp.State
	if aiResp.SchemaVersion > 0 {
		sess.SchemaVersion = aiResp.SchemaVersion
	}
	if len(aiResp.SkillScores) > 0 {
		sess.SkillScores = aiResp.SkillScores
	}
	if len(aiResp.AskedCardIDs) > 0 {
		sess.AskedCardIDs = domain.MergeAskedCardIDs(sess.AskedCardIDs, aiResp.AskedCardIDs)
	}
	if aiResp.NextQuestion != nil && aiResp.NextQuestion.CardID != "" {
		sess.AskedCardIDs = domain.MergeAskedCardIDs(sess.AskedCardIDs, []string{aiResp.NextQuestion.CardID})
	}

	prevQuestion := sess.CurrentQuestion
	nextQuestion := aiResp.NextQuestion
	if aiResp.GuardVerdict.IsBlocked() {
		// Guard blocked: REPEAT (first consecutive block) does not count as a turn;
		// any other concrete policy action (e.g. second consecutive block advancing
		// or ending the session) is counted by AI-service and must increment TurnCount.
		if aiResp.Action != domain.PolicyActionRepeat && aiResp.Action != domain.PolicyActionUnspecified {
			sess.TurnCount++
		}
		if aiResp.SessionFinished {
			nextQuestion = nil
		} else if nextQuestion == nil {
			nextQuestion = prevQuestion
		}
		sess.CurrentQuestion = nextQuestion
	} else {
		sess.TurnCount++
		if aiResp.SessionFinished {
			nextQuestion = nil
		}
		sess.CurrentQuestion = nextQuestion
	}
	sess.StateVersion++

	finalStatus := domain.SessionStatusActive
	if aiResp.SessionFinished {
		finalStatus = domain.SessionStatusCompleted
	}

	turn := domain.Turn{
		SessionID:     sess.ID,
		RequestID:     in.RequestID,
		Question:      prevQuestion,
		AnswerText:    in.AnswerText,
		GuardVerdict:  aiResp.GuardVerdict,
		GuardMessage:  aiResp.GuardMessage,
		Grading:       aiResp.Grading,
		NextQuestion:  nextQuestion,
		SkillScores:   sess.SkillScores,
		SessionStatus: finalStatus,
		IsCompleted:   aiResp.SessionFinished,
		CreatedAt:     now,
	}

	if err := s.repo.SaveTurnAndSession(ctx, expectedVersion, sess, turn); err != nil {
		return SubmitAnswerResult{}, fmt.Errorf("save turn: %w", err)
	}

	if aiResp.SessionFinished {
		if _, err := s.finalizeSession(ctx, sess); err != nil {
			s.log.WarnContext(ctx, "auto end session after final turn failed", "session_id", sess.ID, "error", err)
			return SubmitAnswerResult{}, fmt.Errorf("auto end session: %w", err)
		}
	}

	return SubmitAnswerResult{
		SessionID:    sess.ID,
		Status:       finalStatus,
		GuardVerdict: aiResp.GuardVerdict,
		Grading:      aiResp.Grading,
		NextQuestion: nextQuestion,
		SkillScores:  sess.SkillScores,
		IsCompleted:  aiResp.SessionFinished,
	}, nil
}
