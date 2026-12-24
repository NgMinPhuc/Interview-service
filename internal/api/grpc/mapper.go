package grpcapi

import (
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/NgMinPhuc/Interview-service/gen/proto/common"
	interviewpb "github.com/NgMinPhuc/Interview-service/gen/proto/interview"
	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

func toProtoQuestion(q *domain.QuestionPrompt) *interviewpb.QuestionPrompt {
	if q == nil {
		return nil
	}
	text := q.QuestionText
	if q.LeadInText != "" && text != "" {
		text = q.LeadInText + "\n\n" + text
	}
	return &interviewpb.QuestionPrompt{
		QuestionId:   q.QuestionID,
		TurnIndex:    q.TurnIndex,
		SkillId:      q.SkillID,
		SkillName:    q.SkillName,
		QuestionText: text,
		PolicyAction: commonpb.PolicyAction(q.PolicyAction),
		Sources:      toProtoChunks(q.Sources),
		CardId:       q.CardID,
	}
}

func toProtoGrading(g *domain.TurnGrading) *interviewpb.TurnGrading {
	if g == nil {
		return nil
	}
	var updated *commonpb.SkillScore
	if g.UpdatedScore != nil {
		updated = toProtoScore(*g.UpdatedScore)
	}
	return &interviewpb.TurnGrading{
		TurnIndex:        g.TurnIndex,
		SkillId:          g.SkillID,
		Nuggets:          toProtoNuggets(g.Nuggets),
		RetrievedSources: toProtoChunks(g.RetrievedSources),
		UpdatedScore:     updated,
		GuardVerdict:     commonpb.GuardVerdict(g.GuardVerdict),
	}
}

func toProtoScoreSummaries(in []domain.SkillScoreSummary) []*interviewpb.SkillScoreSummary {
	if len(in) == 0 {
		return nil
	}
	out := make([]*interviewpb.SkillScoreSummary, 0, len(in))
	for _, s := range in {
		out = append(out, &interviewpb.SkillScoreSummary{
			SkillId:    s.SkillID,
			SkillName:  s.SkillName,
			Score:      toProtoScore(s.Score),
			TurnsAsked: s.TurnsAsked,
		})
	}
	return out
}

func toProtoScore(s domain.SkillScore) *commonpb.SkillScore {
	return &commonpb.SkillScore{
		Mean:    s.Mean,
		CiLower: s.CILower,
		CiUpper: s.CIUpper,
		Alpha:   s.Alpha,
		Beta:    s.Beta,
	}
}

func toProtoSkillRefs(in []domain.SkillRef) []*commonpb.SkillRef {
	if len(in) == 0 {
		return nil
	}
	out := make([]*commonpb.SkillRef, 0, len(in))
	for _, r := range in {
		out = append(out, &commonpb.SkillRef{SkillId: r.SkillID, Name: r.Name})
	}
	return out
}

func toProtoChunks(in []domain.ChunkRef) []*commonpb.ChunkRef {
	if len(in) == 0 {
		return nil
	}
	out := make([]*commonpb.ChunkRef, 0, len(in))
	for _, c := range in {
		out = append(out, &commonpb.ChunkRef{
			ChunkId:       c.ChunkID,
			DocumentId:    c.DocumentID,
			DocumentTitle: c.DocumentTitle,
			HeadingPath:   c.HeadingPath,
			Text:          c.Text,
			SkillIds:      c.SkillIDs,
			SourceUrl:     c.SourceURL,
			License:       c.License,
			Attribution:   c.Attribution,
		})
	}
	return out
}

func toProtoNuggets(in []domain.NuggetEvidence) []*commonpb.NuggetEvidence {
	if len(in) == 0 {
		return nil
	}
	out := make([]*commonpb.NuggetEvidence, 0, len(in))
	for _, n := range in {
		out = append(out, &commonpb.NuggetEvidence{
			SkillId:    n.SkillID,
			NuggetId:   n.NuggetID,
			NuggetText: n.NuggetText,
			Importance: commonpb.NuggetImportance(n.Importance),
			Label:      commonpb.NuggetLabel(n.Label),
			Quote:      n.Quote,
			CardId:     n.CardID,
			ChunkIds:   n.ChunkIDs,
		})
	}
	return out
}

func toProtoSessionSummary(s domain.Session) *interviewpb.SessionSummary {
	out := &interviewpb.SessionSummary{
		SessionId:    s.ID,
		CvId:         s.CVID,
		JdId:         s.JDID,
		TargetLevel:  commonpb.SkillLevel(s.TargetLevel),
		Status:       interviewpb.SessionStatus(s.Status),
		TurnCount:    s.TurnCount,
		MaxTurns:     s.MaxTurns,
		OverallScore: s.OverallScore,
		StartedAt:    timestamppb.New(s.StartedAt),
	}
	if s.CompletedAt != nil {
		out.CompletedAt = timestamppb.New(*s.CompletedAt)
	}
	return out
}

func toProtoSessionReport(r domain.Report) *interviewpb.SessionReport {
	skills := make([]*commonpb.SkillReport, 0, len(r.Skills))
	for _, sr := range r.Skills {
		skills = append(skills, &commonpb.SkillReport{
			SkillId:        sr.SkillID,
			SkillName:      sr.SkillName,
			Score:          toProtoScore(sr.Score),
			Nuggets:        toProtoNuggets(sr.Nuggets),
			StudyMaterials: toProtoChunks(sr.StudyMaterials),
			TurnsAsked:     sr.TurnsAsked,
		})
	}
	out := &interviewpb.SessionReport{
		SessionId:        r.SessionID,
		Status:           interviewpb.SessionStatus(r.Status),
		TargetLevel:      commonpb.SkillLevel(r.TargetLevel),
		OverallScore:     r.OverallScore,
		Skills:           skills,
		OutOfKbSkills:    toProtoSkillRefs(r.OutOfKBSkills),
		UserAdvice:       r.UserAdvice,
		RecruiterSummary: r.RecruiterSummary,
		AdminNotes:       r.AdminNotes,
		Disclaimer:       r.Disclaimer,
	}
	if !r.StartedAt.IsZero() {
		out.StartedAt = timestamppb.New(r.StartedAt)
	}
	if !r.CompletedAt.IsZero() {
		out.CompletedAt = timestamppb.New(r.CompletedAt)
	}
	return out
}

func toProtoStartResponse(res application.StartSessionResult) *interviewpb.StartSessionResponse {
	s := res.Session
	return &interviewpb.StartSessionResponse{
		SessionId:     s.ID,
		Status:        interviewpb.SessionStatus(s.Status),
		FirstQuestion: toProtoQuestion(s.CurrentQuestion),
		InitialScores: toProtoScoreSummaries(s.SkillScores),
		OutOfKbSkills: toProtoSkillRefs(s.OutOfKBSkills),
		StartedAt:     timestamppb.New(s.StartedAt),
	}
}

func toProtoSubmitResponse(res application.SubmitAnswerResult) *interviewpb.SubmitAnswerResponse {
	return &interviewpb.SubmitAnswerResponse{
		SessionId:    res.SessionID,
		Status:       interviewpb.SessionStatus(res.Status),
		GuardVerdict: commonpb.GuardVerdict(res.GuardVerdict),
		Grading:      toProtoGrading(res.Grading),
		NextQuestion: toProtoQuestion(res.NextQuestion),
		SkillScores:  toProtoScoreSummaries(res.SkillScores),
		IsCompleted:  res.IsCompleted,
	}
}

func toProtoGetSessionResponse(s domain.Session) *interviewpb.GetSessionResponse {
	out := &interviewpb.GetSessionResponse{
		SessionId:       s.ID,
		CvId:            s.CVID,
		JdId:            s.JDID,
		TargetLevel:     commonpb.SkillLevel(s.TargetLevel),
		Status:          interviewpb.SessionStatus(s.Status),
		TurnCount:       s.TurnCount,
		CurrentQuestion: toProtoQuestion(s.CurrentQuestion),
		SkillScores:     toProtoScoreSummaries(s.SkillScores),
		OutOfKbSkills:   toProtoSkillRefs(s.OutOfKBSkills),
		StartedAt:       timestamppb.New(s.StartedAt),
	}
	if s.CompletedAt != nil {
		out.CompletedAt = timestamppb.New(*s.CompletedAt)
	}
	return out
}
