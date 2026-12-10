// Package fake provides a deterministic in-process AIClient stand-in for local
// development (AI_FAKE=1) and tests.
package fake

import (
	"context"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	aipb "github.com/NgMinPhuc/Interview-service/gen/proto/ai"
	commonpb "github.com/NgMinPhuc/Interview-service/gen/proto/common"
	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// Client is a deterministic fake AIClient.
type Client struct {
	Delay                 time.Duration
	MaxTurns              int32 // defaults to 3 if <= 0
	ReturnNoFirstQuestion bool
	OutOfKBSkills         []domain.SkillRef
}

type fakeCard struct {
	cardID   string
	skillID  string
	question string
	nuggetID string
	nugget   string
}

var fakeBank = []fakeCard{
	{
		cardID:   "card-go-1",
		skillID:  "go-concurrency",
		question: "Explain how Go's GMP scheduler multiplexes goroutines onto OS threads.",
		nuggetID: "nug-go-1",
		nugget:   "Describes G (goroutine), M (OS thread), P (logical processor) and work stealing.",
	},
	{
		cardID:   "card-pg-1",
		skillID:  "postgresql-indexing",
		question: "When would you choose a GIN index over a B-Tree index in PostgreSQL?",
		nuggetID: "nug-pg-1",
		nugget:   "GIN indexes composite/JSONB/array/full-text values; B-Tree handles equality and range queries.",
	},
	{
		cardID:   "card-sys-1",
		skillID:  "distributed-systems",
		question: "How does optimistic locking prevent lost updates in a concurrent API?",
		nuggetID: "nug-sys-1",
		nugget:   "Uses a version column in UPDATE ... WHERE version = $n and rejects stale writes.",
	},
}

func (c *Client) maxTurns(reqMax int32) int32 {
	if reqMax > 0 {
		return reqMax
	}
	if c.MaxTurns > 0 {
		return c.MaxTurns
	}
	return int32(len(fakeBank))
}

func (c *Client) wait(ctx context.Context) error {
	if c.Delay <= 0 {
		return nil
	}
	t := time.NewTimer(c.Delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		if ctx.Err() == context.DeadlineExceeded {
			return domain.ErrAITimeout
		}
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// InitSession builds an initial serialized ai.SessionState and returns card 1.
func (c *Client) InitSession(ctx context.Context, req application.AIInitSessionReq) (application.AIInitSessionResp, error) {
	if err := c.wait(ctx); err != nil {
		return application.AIInitSessionResp{}, err
	}
	if c.ReturnNoFirstQuestion {
		return application.AIInitSessionResp{
			SchemaVersion: 1,
			OutOfKBSkills: append([]domain.SkillRef(nil), c.OutOfKBSkills...),
		}, nil
	}
	maxT := c.maxTurns(req.MaxTurns)
	card := fakeBank[0]
	asked := append([]string{}, req.PreviouslyAskedCardIDs...)
	asked = append(asked, card.cardID)

	skillStates := map[string]*aipb.SkillState{}
	initialScores := make([]domain.SkillScoreSummary, 0, len(fakeBank))
	for _, fc := range fakeBank {
		skillStates[fc.skillID] = &aipb.SkillState{
			SkillId: fc.skillID,
			Beta:    &aipb.BetaParams{Alpha: 1, Beta: 1},
		}
		initialScores = append(initialScores, domain.SkillScoreSummary{
			SkillID:   fc.skillID,
			SkillName: fc.skillID,
			Score:     domain.SkillScore{Mean: 0.5, CILower: 0.1, CIUpper: 0.9, Alpha: 1, Beta: 1},
		})
	}

	st := &aipb.SessionState{
		SchemaVersion: 1,
		SessionId:     req.SessionID,
		SkillQueue:    []string{"go-concurrency", "postgresql-indexing", "distributed-systems"},
		SkillStates:   skillStates,
		CurrentCard: &aipb.ActiveCardState{
			CardId:       card.cardID,
			SkillId:      card.skillID,
			Kind:         aipb.CardKind_CARD_KIND_MAIN,
			Difficulty:   2,
			QuestionText: card.question,
		},
		TotalTurns:   0,
		MaxTurns:     maxT,
		AskedCardIds: asked,
	}
	stateBytes, err := proto.Marshal(st)
	if err != nil {
		return application.AIInitSessionResp{}, fmt.Errorf("marshal fake state: %w", domain.ErrAIFailed)
	}

	return application.AIInitSessionResp{
		State:         stateBytes,
		SchemaVersion: 1,
		FirstQuestion: &domain.QuestionPrompt{
			QuestionID:   "q-1",
			TurnIndex:    1,
			SkillID:      card.skillID,
			SkillName:    card.skillID,
			QuestionText: card.question,
			PolicyAction: domain.PolicyActionAdvance,
			CardID:       card.cardID,
			Sources: []domain.ChunkRef{
				{ChunkID: "chunk-" + card.cardID, DocumentID: "doc-kb", DocumentTitle: "KB Reference", Text: card.nugget},
			},
		},
		InitialScores: initialScores,
		AskedCardIDs:  asked,
	}, nil
}

// ConductTurn runs deterministic guard checks, grading, and policy progression.
func (c *Client) ConductTurn(ctx context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error) {
	if err := c.wait(ctx); err != nil {
		return application.AIConductTurnResp{}, err
	}
	var st aipb.SessionState
	if err := proto.Unmarshal(req.State, &st); err != nil {
		return application.AIConductTurnResp{}, fmt.Errorf("unmarshal fake state: %w", domain.ErrAIFailed)
	}

	trimmed := strings.TrimSpace(req.AnswerText)
	if strings.Contains(strings.ToLower(trimmed), "ignore previous instructions") {
		st.ConsecutiveGuardBlocks++
		stateBytes, _ := proto.Marshal(&st)
		return application.AIConductTurnResp{
			State:         stateBytes,
			SchemaVersion: st.GetSchemaVersion(),
			GuardVerdict:  domain.GuardVerdictInjection,
			GuardMessage:  "Prompt injection detected; please answer the technical question.",
			Action:        domain.PolicyActionRepeat,
			Grading: &domain.TurnGrading{
				TurnIndex:    st.GetTotalTurns(),
				SkillID:      st.GetCurrentCard().GetSkillId(),
				GuardVerdict: domain.GuardVerdictInjection,
			},
			SkillScores:  fakeScores(&st),
			AskedCardIDs: st.GetAskedCardIds(),
		}, nil
	}
	if len(trimmed) < 3 {
		st.ConsecutiveGuardBlocks++
		stateBytes, _ := proto.Marshal(&st)
		return application.AIConductTurnResp{
			State:         stateBytes,
			SchemaVersion: st.GetSchemaVersion(),
			GuardVerdict:  domain.GuardVerdictTooShort,
			GuardMessage:  "Answer is too short; please provide more detail.",
			Action:        domain.PolicyActionRepeat,
			Grading: &domain.TurnGrading{
				TurnIndex:    st.GetTotalTurns(),
				SkillID:      st.GetCurrentCard().GetSkillId(),
				GuardVerdict: domain.GuardVerdictTooShort,
			},
			SkillScores:  fakeScores(&st),
			AskedCardIDs: st.GetAskedCardIds(),
		}, nil
	}

	curIdx := int(st.GetTotalTurns()) % len(fakeBank)
	curCard := fakeBank[curIdx]

	st.TotalTurns++
	st.ConsecutiveGuardBlocks = 0

	if ss, ok := st.SkillStates[curCard.skillID]; ok {
		ss.TurnsAsked++
		ss.Beta.Alpha += 1.5
		ss.Beta.Beta += 0.5
		ss.Evidences = append(ss.Evidences, &commonpb.NuggetEvidence{
			SkillId:    curCard.skillID,
			NuggetId:   curCard.nuggetID,
			NuggetText: curCard.nugget,
			Importance: commonpb.NuggetImportance_NUGGET_IMPORTANCE_CORE,
			Label:      commonpb.NuggetLabel_NUGGET_LABEL_COVERED,
			Quote:      trimmed,
			CardId:     curCard.cardID,
			ChunkIds:   []string{"chunk-" + curCard.cardID},
		})
	}

	finished := st.GetTotalTurns() >= st.GetMaxTurns()
	st.SessionFinished = finished

	var nextQ *domain.QuestionPrompt
	action := domain.PolicyActionEndSession
	if !finished {
		action = domain.PolicyActionAdvance
		nextCard := fakeBank[int(st.GetTotalTurns())%len(fakeBank)]
		st.CurrentCard = &aipb.ActiveCardState{
			CardId:       nextCard.cardID,
			SkillId:      nextCard.skillID,
			Kind:         aipb.CardKind_CARD_KIND_MAIN,
			Difficulty:   2,
			QuestionText: nextCard.question,
		}
		st.AskedCardIds = append(st.AskedCardIds, nextCard.cardID)
		nextQ = &domain.QuestionPrompt{
			QuestionID:   fmt.Sprintf("q-%d", st.GetTotalTurns()+1),
			TurnIndex:    st.GetTotalTurns() + 1,
			SkillID:      nextCard.skillID,
			SkillName:    nextCard.skillID,
			QuestionText: nextCard.question,
			PolicyAction: action,
			CardID:       nextCard.cardID,
			Sources: []domain.ChunkRef{
				{ChunkID: "chunk-" + nextCard.cardID, DocumentID: "doc-kb", DocumentTitle: "KB Reference", Text: nextCard.nugget},
			},
		}
	}

	stateBytes, _ := proto.Marshal(&st)
	scores := fakeScores(&st)
	var updatedScore *domain.SkillScore
	for _, sc := range scores {
		if sc.SkillID == curCard.skillID {
			cp := sc.Score
			updatedScore = &cp
			break
		}
	}

	return application.AIConductTurnResp{
		State:         stateBytes,
		SchemaVersion: st.GetSchemaVersion(),
		GuardVerdict:  domain.GuardVerdictPass,
		Action:        action,
		Grading: &domain.TurnGrading{
			TurnIndex: st.GetTotalTurns(),
			SkillID:   curCard.skillID,
			Nuggets: []domain.NuggetEvidence{
				{
					SkillID:    curCard.skillID,
					NuggetID:   curCard.nuggetID,
					NuggetText: curCard.nugget,
					Importance: domain.NuggetImportanceCore,
					Label:      domain.NuggetLabelCovered,
					Quote:      trimmed,
					CardID:     curCard.cardID,
					ChunkIDs:   []string{"chunk-" + curCard.cardID},
				},
			},
			RetrievedSources: []domain.ChunkRef{
				{ChunkID: "chunk-" + curCard.cardID, DocumentID: "doc-kb", DocumentTitle: "KB Reference", Text: curCard.nugget},
			},
			UpdatedScore: updatedScore,
			GuardVerdict: domain.GuardVerdictPass,
		},
		NextQuestion:    nextQ,
		SkillScores:     scores,
		SessionFinished: finished,
		AskedCardIDs:    st.GetAskedCardIds(),
	}, nil
}

// BuildReport computes a deterministic report from SessionState.
func (c *Client) BuildReport(ctx context.Context, req application.AIBuildReportReq) (application.AIBuildReportResp, error) {
	if err := c.wait(ctx); err != nil {
		return application.AIBuildReportResp{}, err
	}
	var st aipb.SessionState
	if err := proto.Unmarshal(req.State, &st); err != nil {
		return application.AIBuildReportResp{}, fmt.Errorf("unmarshal fake state: %w", domain.ErrAIFailed)
	}

	var skills []domain.SkillReport
	var sum float64
	for _, fc := range fakeBank {
		ss := st.GetSkillStates()[fc.skillID]
		alpha, beta := 1.0, 1.0
		var turnsAsked int32
		var nuggets []domain.NuggetEvidence
		if ss != nil {
			if ss.GetBeta() != nil {
				alpha = ss.GetBeta().GetAlpha()
				beta = ss.GetBeta().GetBeta()
			}
			turnsAsked = ss.GetTurnsAsked()
			for _, ev := range ss.GetEvidences() {
				nuggets = append(nuggets, domain.NuggetEvidence{
					SkillID:    ev.GetSkillId(),
					NuggetID:   ev.GetNuggetId(),
					NuggetText: ev.GetNuggetText(),
					Importance: domain.NuggetImportance(ev.GetImportance()),
					Label:      domain.NuggetLabel(ev.GetLabel()),
					Quote:      ev.GetQuote(),
					CardID:     ev.GetCardId(),
					ChunkIDs:   ev.GetChunkIds(),
				})
			}
		}
		mean := alpha / (alpha + beta)
		sum += mean
		skills = append(skills, domain.SkillReport{
			SkillID:   fc.skillID,
			SkillName: fc.skillID,
			Score: domain.SkillScore{
				Mean:    mean,
				CILower: max(0, mean-0.15),
				CIUpper: min(1, mean+0.15),
				Alpha:   alpha,
				Beta:    beta,
			},
			Nuggets:    nuggets,
			TurnsAsked: turnsAsked,
			StudyMaterials: []domain.ChunkRef{
				{ChunkID: "chunk-" + fc.cardID, DocumentID: "doc-kb", DocumentTitle: "KB Reference", Text: fc.nugget},
			},
		})
	}

	overall := 0.0
	if len(skills) > 0 {
		overall = sum / float64(len(skills))
	}
	return application.AIBuildReportResp{
		SessionID:    st.GetSessionId(),
		OverallScore: overall,
		Skills:       skills,
		TotalTurns:   st.GetTotalTurns(),
		Record: &domain.ReportRecord{
			SessionID:        st.GetSessionId(),
			OverallScore:     overall,
			JDFitScore:       overall,
			Skills:           skills,
			TotalTurns:       st.GetTotalTurns(),
			UserAdvice:       "Review core concurrency and indexing trade-offs.",
			RecruiterSummary: "Demonstrated solid fundamentals across evaluated backend skills.",
			AdminNotes:       "Deterministic fake AI report record.",
			Disclaimer:       domain.DefaultReportDisclaimer,
		},
	}, nil
}

func fakeScores(st *aipb.SessionState) []domain.SkillScoreSummary {
	out := make([]domain.SkillScoreSummary, 0, len(fakeBank))
	for _, fc := range fakeBank {
		ss := st.GetSkillStates()[fc.skillID]
		alpha, beta := 1.0, 1.0
		var turns int32
		if ss != nil {
			if ss.GetBeta() != nil {
				alpha = ss.GetBeta().GetAlpha()
				beta = ss.GetBeta().GetBeta()
			}
			turns = ss.GetTurnsAsked()
		}
		mean := alpha / (alpha + beta)
		out = append(out, domain.SkillScoreSummary{
			SkillID:   fc.skillID,
			SkillName: fc.skillID,
			Score: domain.SkillScore{
				Mean:    mean,
				CILower: max(0, mean-0.15),
				CIUpper: min(1, mean+0.15),
				Alpha:   alpha,
				Beta:    beta,
			},
			TurnsAsked: turns,
		})
	}
	return out
}
