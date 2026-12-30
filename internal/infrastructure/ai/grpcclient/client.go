// Package grpcclient implements application.AIClient over gRPC to AI-service's
// stateless SessionService.
package grpcclient

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	aipb "github.com/NgMinPhuc/Interview-service/gen/proto/ai"
	commonpb "github.com/NgMinPhuc/Interview-service/gen/proto/common"
	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// Client talks to ai.SessionService over gRPC.
type Client struct {
	stub aipb.SessionServiceClient
}

// New constructs an AI gRPC client on conn.
func New(conn grpc.ClientConnInterface) *Client {
	return &Client{stub: aipb.NewSessionServiceClient(conn)}
}

// InitSession calls ai.SessionService/InitSession.
func (c *Client) InitSession(ctx context.Context, req application.AIInitSessionReq) (application.AIInitSessionResp, error) {
	pbReq := &aipb.InitSessionRequest{
		SessionId:              req.SessionID,
		Profile:                toProtoProfile(req.Profile),
		PreviouslyAskedCardIds: req.PreviouslyAskedCardIDs,
		MaxTurns:               req.MaxTurns,
	}
	resp, err := c.stub.InitSession(ctx, pbReq)
	if err != nil {
		return application.AIInitSessionResp{}, mapAIError(ctx, "InitSession", err)
	}
	stateBytes, err := proto.Marshal(resp.GetState())
	if err != nil {
		return application.AIInitSessionResp{}, fmt.Errorf("marshal SessionState: %w", domain.ErrAIFailed)
	}
	state := resp.GetState()
	firstQ := promptFromActiveCard(resp.GetFirstCard(), resp.GetFirstQuestion(), 1, domain.PolicyActionAdvance, resp.GetFirstQuestionSources())
	return application.AIInitSessionResp{
		State:         stateBytes,
		SchemaVersion: state.GetSchemaVersion(),
		MaxTurns:      state.GetMaxTurns(),
		FirstQuestion: firstQ,
		InitialScores: scoresFromState(state),
		OutOfKBSkills: fromProtoSkillRefs(resp.GetOutOfKbSkills()),
		AskedCardIDs:  state.GetAskedCardIds(),
	}, nil
}

// ConductTurn calls ai.SessionService/ConductTurn.
func (c *Client) ConductTurn(ctx context.Context, req application.AIConductTurnReq) (application.AIConductTurnResp, error) {
	var state aipb.SessionState
	if err := proto.Unmarshal(req.State, &state); err != nil {
		return application.AIConductTurnResp{}, fmt.Errorf("unmarshal SessionState: %w", domain.ErrInternal)
	}
	resp, err := c.stub.ConductTurn(ctx, &aipb.ConductTurnRequest{
		RequestId:  req.RequestID,
		State:      &state,
		AnswerText: req.AnswerText,
	})
	if err != nil {
		return application.AIConductTurnResp{}, mapAIError(ctx, "ConductTurn", err)
	}
	newState := resp.GetState()
	stateBytes, err := proto.Marshal(newState)
	if err != nil {
		return application.AIConductTurnResp{}, fmt.Errorf("marshal SessionState: %w", domain.ErrAIFailed)
	}

	verdict := domain.GuardVerdict(resp.GetGuardVerdict())
	if verdict == domain.GuardVerdictUnspecified {
		verdict = domain.GuardVerdictPass
	}
	scores := scoresFromState(newState)

	var updatedScore *domain.SkillScore
	skillID := state.GetCurrentCard().GetSkillId()
	for _, sc := range scores {
		if sc.SkillID == skillID {
			copyScore := sc.Score
			updatedScore = &copyScore
			break
		}
	}

	grading := &domain.TurnGrading{
		TurnIndex:        newState.GetTotalTurns(),
		SkillID:          skillID,
		Nuggets:          fromProtoNuggets(resp.GetTurnEvidences()),
		RetrievedSources: fromProtoChunks(resp.GetRetrievedSources()),
		UpdatedScore:     updatedScore,
		GuardVerdict:     verdict,
	}

	var nextQ *domain.QuestionPrompt
	if !resp.GetSessionFinished() && (resp.GetNextQuestion() != "" || resp.GetNextCard() != nil) {
		nextQ = promptFromActiveCard(resp.GetNextCard(), resp.GetNextQuestion(), newState.GetTotalTurns()+1, domain.PolicyAction(resp.GetAction()), resp.GetNextQuestionSources())
	}

	return application.AIConductTurnResp{
		State:           stateBytes,
		SchemaVersion:   newState.GetSchemaVersion(),
		GuardVerdict:    verdict,
		GuardMessage:    resp.GetGuardMessage(),
		Action:          domain.PolicyAction(resp.GetAction()),
		Grading:         grading,
		NextQuestion:    nextQ,
		SkillScores:     scores,
		SessionFinished: resp.GetSessionFinished(),
		AskedCardIDs:    newState.GetAskedCardIds(),
	}, nil
}

// BuildReport calls ai.SessionService/BuildReport.
func (c *Client) BuildReport(ctx context.Context, req application.AIBuildReportReq) (application.AIBuildReportResp, error) {
	var state aipb.SessionState
	if err := proto.Unmarshal(req.State, &state); err != nil {
		return application.AIBuildReportResp{}, fmt.Errorf("unmarshal SessionState: %w", domain.ErrInternal)
	}
	resp, err := c.stub.BuildReport(ctx, &aipb.BuildReportRequest{State: &state})
	if err != nil {
		return application.AIBuildReportResp{}, mapAIError(ctx, "BuildReport", err)
	}
	return application.AIBuildReportResp{
		SessionID:     resp.GetSessionId(),
		OverallScore:  resp.GetOverallScore(),
		Skills:        fromProtoSkillReports(resp.GetSkillReports()),
		OutOfKBSkills: fromProtoSkillRefs(resp.GetOutOfKbSkills()),
		TotalTurns:    resp.GetTotalTurns(),
		Record:        fromProtoReportRecord(resp.GetRecord()),
	}, nil
}

func fromProtoSkillReports(in []*commonpb.SkillReport) []domain.SkillReport {
	if len(in) == 0 {
		return nil
	}
	out := make([]domain.SkillReport, 0, len(in))
	for _, sr := range in {
		out = append(out, domain.SkillReport{
			SkillID:        sr.GetSkillId(),
			SkillName:      sr.GetSkillName(),
			Score:          fromProtoScore(sr.GetScore()),
			Nuggets:        fromProtoNuggets(sr.GetNuggets()),
			StudyMaterials: fromProtoChunks(sr.GetStudyMaterials()),
			TurnsAsked:     sr.GetTurnsAsked(),
		})
	}
	return out
}

func fromProtoReportRecord(rec *aipb.ReportRecord) *domain.ReportRecord {
	if rec == nil {
		return nil
	}
	return &domain.ReportRecord{
		SessionID:        rec.GetSessionId(),
		OverallScore:     rec.GetOverallScore(),
		JDFitScore:       rec.GetJdFitScore(),
		Skills:           fromProtoSkillReports(rec.GetSkillReports()),
		OutOfKBSkills:    fromProtoSkillRefs(rec.GetOutOfKbSkills()),
		Strengths:        append([]string(nil), rec.GetStrengths()...),
		CVContradictions: append([]string(nil), rec.GetCvContradictions()...),
		TotalTurns:       rec.GetTotalTurns(),
		UserAdvice:       rec.GetUserAdvice(),
		RecruiterSummary: rec.GetRecruiterSummary(),
		AdminNotes:       rec.GetAdminNotes(),
		Disclaimer:       rec.GetDisclaimer(),
		Trace:            append([]string(nil), rec.GetTrace()...),
	}
}

func mapAIError(ctx context.Context, rpc string, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) && (status.Code(err) == codes.Canceled || errors.Is(err, context.Canceled)) {
		return fmt.Errorf("ai %s: %v: %w", rpc, err, context.Canceled)
	}
	switch status.Code(err) {
	case codes.DeadlineExceeded:
		return fmt.Errorf("ai %s: %v: %w", rpc, err, domain.ErrAITimeout)
	case codes.Unavailable:
		return fmt.Errorf("ai %s: %v: %w", rpc, err, domain.ErrAIUnavailable)
	case codes.ResourceExhausted:
		return fmt.Errorf("ai %s: %v: %w", rpc, err, domain.ErrAIResourceExhausted)
	case codes.InvalidArgument:
		return fmt.Errorf("ai %s: %v: %w", rpc, err, domain.ErrInvalidArgument)
	case codes.FailedPrecondition:
		return fmt.Errorf("ai %s: %v: %w", rpc, err, domain.ErrAIFailedPrecondition)
	default:
		return fmt.Errorf("ai %s: %v: %w", rpc, err, domain.ErrAIFailed)
	}
}

func promptFromActiveCard(card *aipb.ActiveCardState, qText string, turnIdx int32, action domain.PolicyAction, sources []*commonpb.ChunkRef) *domain.QuestionPrompt {
	if card == nil && qText == "" {
		return nil
	}
	text := qText
	if text == "" && card != nil {
		text = card.GetQuestionText()
	}
	q := &domain.QuestionPrompt{
		TurnIndex:    turnIdx,
		QuestionText: text,
		PolicyAction: action,
		Sources:      fromProtoChunks(sources),
	}
	if card != nil {
		q.SkillID = card.GetSkillId()
		q.SkillName = card.GetSkillId()
		q.LeadInText = card.GetLeadInText()
		q.CardID = card.GetCardId()
	}
	return q
}

func scoresFromState(state *aipb.SessionState) []domain.SkillScoreSummary {
	if state == nil || len(state.GetSkillStates()) == 0 {
		return nil
	}
	keys := make([]string, 0, len(state.GetSkillStates()))
	for k := range state.GetSkillStates() {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]domain.SkillScoreSummary, 0, len(keys))
	for _, k := range keys {
		st := state.GetSkillStates()[k]
		alpha := st.GetBeta().GetAlpha()
		beta := st.GetBeta().GetBeta()
		if alpha <= 0 {
			alpha = 1
		}
		if beta <= 0 {
			beta = 1
		}
		mean := alpha / (alpha + beta)
		sd := math.Sqrt((alpha * beta) / ((alpha + beta) * (alpha + beta) * (alpha + beta + 1)))
		lo := math.Max(0, mean-1.96*sd)
		hi := math.Min(1, mean+1.96*sd)
		out = append(out, domain.SkillScoreSummary{
			SkillID:   st.GetSkillId(),
			SkillName: st.GetSkillId(),
			Score: domain.SkillScore{
				Mean:    mean,
				CILower: lo,
				CIUpper: hi,
				Alpha:   alpha,
				Beta:    beta,
			},
			TurnsAsked: st.GetTurnsAsked(),
		})
	}
	return out
}

func toProtoProfile(p domain.CandidateProfile) *commonpb.CandidateProfile {
	jdSkills := make([]*commonpb.JdSkill, 0, len(p.JDSkills))
	for _, js := range p.JDSkills {
		jdSkills = append(jdSkills, &commonpb.JdSkill{
			SkillId:       js.SkillID,
			RequiredLevel: commonpb.SkillLevel(js.RequiredLevel),
			Weight:        js.Weight,
		})
	}
	passages := make([]*commonpb.CvPassage, 0, len(p.CVPassages))
	for _, cp := range p.CVPassages {
		passages = append(passages, &commonpb.CvPassage{
			PassageId: cp.PassageID,
			Type:      commonpb.CvPassageType(cp.Type),
			Text:      cp.Text,
			Embedding: cp.Embedding,
		})
	}
	return &commonpb.CandidateProfile{
		CvId:        p.CVID,
		JdId:        p.JDID,
		TargetLevel: commonpb.SkillLevel(p.TargetLevel),
		CvSkillIds:  p.CVSkillIDs,
		JdSkills:    jdSkills,
		GapSkillIds: p.GapSkillIDs,
		CvPassages:  passages,
		JdTitle:     p.JDTitle,
		JdText:      p.JDText,
	}
}

func fromProtoScore(s *commonpb.SkillScore) domain.SkillScore {
	if s == nil {
		return domain.SkillScore{}
	}
	return domain.SkillScore{
		Mean:    s.GetMean(),
		CILower: s.GetCiLower(),
		CIUpper: s.GetCiUpper(),
		Alpha:   s.GetAlpha(),
		Beta:    s.GetBeta(),
	}
}

func fromProtoSkillRefs(in []*commonpb.SkillRef) []domain.SkillRef {
	if len(in) == 0 {
		return nil
	}
	out := make([]domain.SkillRef, 0, len(in))
	for _, r := range in {
		out = append(out, domain.SkillRef{SkillID: r.GetSkillId(), Name: r.GetName()})
	}
	return out
}

func fromProtoChunks(in []*commonpb.ChunkRef) []domain.ChunkRef {
	if len(in) == 0 {
		return nil
	}
	out := make([]domain.ChunkRef, 0, len(in))
	for _, c := range in {
		out = append(out, domain.ChunkRef{
			ChunkID:       c.GetChunkId(),
			DocumentID:    c.GetDocumentId(),
			DocumentTitle: c.GetDocumentTitle(),
			HeadingPath:   c.GetHeadingPath(),
			Text:          c.GetText(),
			SkillIDs:      c.GetSkillIds(),
			SourceURL:     c.GetSourceUrl(),
			License:       c.GetLicense(),
			Attribution:   c.GetAttribution(),
		})
	}
	return out
}

func fromProtoNuggets(in []*commonpb.NuggetEvidence) []domain.NuggetEvidence {
	if len(in) == 0 {
		return nil
	}
	out := make([]domain.NuggetEvidence, 0, len(in))
	for _, n := range in {
		out = append(out, domain.NuggetEvidence{
			SkillID:    n.GetSkillId(),
			NuggetID:   n.GetNuggetId(),
			NuggetText: n.GetNuggetText(),
			Importance: domain.NuggetImportance(n.GetImportance()),
			Label:      domain.NuggetLabel(n.GetLabel()),
			Quote:      n.GetQuote(),
			CardID:     n.GetCardId(),
			ChunkIDs:   n.GetChunkIds(),
		})
	}
	return out
}
