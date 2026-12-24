package application

import (
	"context"
	"fmt"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// StartSessionInput holds the request fields for StartSession.
type StartSessionInput struct {
	CVID      string
	JDID      string
	TurnLimit int32
}

// StartSessionResult is returned by StartSession.
type StartSessionResult struct {
	Session domain.Session
}

// StartSession fetches the candidate profile from CV-service, collects card IDs
// asked in prior sessions, initializes SessionState via AI-service, and persists
// the new ACTIVE session plus its opening turn.
func (s *Service) StartSession(ctx context.Context, in StartSessionInput) (StartSessionResult, error) {
	p, err := requirePrincipal(ctx)
	if err != nil {
		return StartSessionResult{}, err
	}
	if err := domain.ValidateStartInput(in.CVID, in.JDID); err != nil {
		return StartSessionResult{}, err
	}
	if err := domain.ValidateTurnLimit(in.TurnLimit); err != nil {
		return StartSessionResult{}, err
	}

	cvCtx, cancelCV := context.WithTimeout(ctx, s.opt.CVTimeout)
	defer cancelCV()
	profile, err := s.cv.GetProfile(cvCtx, in.CVID, in.JDID)
	if err != nil {
		return StartSessionResult{}, fmt.Errorf("cv get profile: %w", err)
	}
	if profile.CVID == "" {
		profile.CVID = in.CVID
	}
	if profile.JDID == "" {
		profile.JDID = in.JDID
	}

	prevCards, err := s.repo.ListUserAskedCardIDs(ctx, p.UserID)
	if err != nil {
		return StartSessionResult{}, fmt.Errorf("list asked cards: %w", err)
	}

	maxTurns := s.opt.DefaultMaxTurns
	if in.TurnLimit > 0 {
		maxTurns = in.TurnLimit
	}

	sessionID := s.ids.NewID()
	aiCtx, cancelAI := context.WithTimeout(ctx, s.opt.InitTimeout)
	defer cancelAI()
	aiResp, err := s.ai.InitSession(aiCtx, AIInitSessionReq{
		SessionID:              sessionID,
		Profile:                profile,
		PreviouslyAskedCardIDs: prevCards,
		MaxTurns:               maxTurns,
	})
	if err != nil {
		return StartSessionResult{}, fmt.Errorf("ai init session: %w", err)
	}
	if aiResp.FirstQuestion == nil {
		return StartSessionResult{}, domain.NoQuestionsAvailable(aiResp.OutOfKBSkills)
	}

	now := s.clock.Now().UTC()
	if aiResp.FirstQuestion.QuestionID == "" {
		aiResp.FirstQuestion.QuestionID = s.ids.NewID()
	}
	askedCards := aiResp.AskedCardIDs
	if aiResp.FirstQuestion.CardID != "" {
		askedCards = domain.MergeAskedCardIDs(askedCards, []string{aiResp.FirstQuestion.CardID})
	}

	sess := domain.NewSession(
		sessionID,
		p.UserID,
		profile,
		aiResp.State,
		aiResp.SchemaVersion,
		aiResp.FirstQuestion,
		aiResp.InitialScores,
		aiResp.OutOfKBSkills,
		askedCards,
		now,
	)
	resolvedMaxTurns := aiResp.MaxTurns
	if resolvedMaxTurns <= 0 {
		resolvedMaxTurns = maxTurns
	}
	sess.MaxTurns = resolvedMaxTurns

	initialTurn := &domain.Turn{
		SessionID:     sess.ID,
		TurnNo:        0,
		Question:      aiResp.FirstQuestion,
		SessionStatus: domain.SessionStatusActive,
		SkillScores:   aiResp.InitialScores,
		CreatedAt:     now,
	}

	if err := s.repo.CreateSession(ctx, sess, initialTurn); err != nil {
		return StartSessionResult{}, fmt.Errorf("create session: %w", err)
	}
	return StartSessionResult{Session: sess}, nil
}
