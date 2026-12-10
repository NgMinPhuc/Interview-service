// Package codec encodes and decodes canonical protobuf blobs stored in Postgres.
package codec

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	aipb "github.com/NgMinPhuc/Interview-service/gen/proto/ai"
	commonpb "github.com/NgMinPhuc/Interview-service/gen/proto/common"
	interviewpb "github.com/NgMinPhuc/Interview-service/gen/proto/interview"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// ProtoReportCodec marshals/unmarshals domain.Report <-> interview.SessionReport proto bytes.
type ProtoReportCodec struct{}

// MarshalReport serializes r to canonical protobuf bytes.
func (ProtoReportCodec) MarshalReport(r domain.Report) ([]byte, error) {
	return proto.Marshal(ToProtoReport(r))
}

// UnmarshalReport decodes canonical protobuf bytes into a domain.Report.
func (ProtoReportCodec) UnmarshalReport(b []byte) (domain.Report, error) {
	var pb interviewpb.SessionReport
	if err := proto.Unmarshal(b, &pb); err != nil {
		return domain.Report{}, err
	}
	return FromProtoReport(&pb, b), nil
}

// MarshalReportRecord serializes r to canonical ai.ReportRecord protobuf bytes.
func (ProtoReportCodec) MarshalReportRecord(r domain.ReportRecord) ([]byte, error) {
	return proto.Marshal(ToProtoReportRecord(r))
}

// UnmarshalReportRecord decodes canonical ai.ReportRecord protobuf bytes into a domain.ReportRecord.
func (ProtoReportCodec) UnmarshalReportRecord(b []byte) (domain.ReportRecord, error) {
	var pb aipb.ReportRecord
	if err := proto.Unmarshal(b, &pb); err != nil {
		return domain.ReportRecord{}, err
	}
	return FromProtoReportRecord(&pb), nil
}

// ToProtoReport converts domain.Report to *interviewpb.SessionReport.
func ToProtoReport(r domain.Report) *interviewpb.SessionReport {
	skills := make([]*commonpb.SkillReport, 0, len(r.Skills))
	for _, s := range r.Skills {
		nuggets := make([]*commonpb.NuggetEvidence, 0, len(s.Nuggets))
		for _, n := range s.Nuggets {
			nuggets = append(nuggets, &commonpb.NuggetEvidence{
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
		materials := make([]*commonpb.ChunkRef, 0, len(s.StudyMaterials))
		for _, c := range s.StudyMaterials {
			materials = append(materials, &commonpb.ChunkRef{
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
		skills = append(skills, &commonpb.SkillReport{
			SkillId:   s.SkillID,
			SkillName: s.SkillName,
			Score: &commonpb.SkillScore{
				Mean:    s.Score.Mean,
				CiLower: s.Score.CILower,
				CiUpper: s.Score.CIUpper,
				Alpha:   s.Score.Alpha,
				Beta:    s.Score.Beta,
			},
			Nuggets:        nuggets,
			StudyMaterials: materials,
			TurnsAsked:     s.TurnsAsked,
		})
	}
	outOfKB := make([]*commonpb.SkillRef, 0, len(r.OutOfKBSkills))
	for _, sk := range r.OutOfKBSkills {
		outOfKB = append(outOfKB, &commonpb.SkillRef{SkillId: sk.SkillID, Name: sk.Name})
	}
	pb := &interviewpb.SessionReport{
		SessionId:        r.SessionID,
		Status:           interviewpb.SessionStatus(r.Status),
		TargetLevel:      commonpb.SkillLevel(r.TargetLevel),
		OverallScore:     r.OverallScore,
		Skills:           skills,
		OutOfKbSkills:    outOfKB,
		UserAdvice:       r.UserAdvice,
		RecruiterSummary: r.RecruiterSummary,
		AdminNotes:       r.AdminNotes,
		Disclaimer:       r.Disclaimer,
	}
	if !r.StartedAt.IsZero() {
		pb.StartedAt = timestamppb.New(r.StartedAt)
	}
	if !r.CompletedAt.IsZero() {
		pb.CompletedAt = timestamppb.New(r.CompletedAt)
	}
	return pb
}

// FromProtoReport converts *interviewpb.SessionReport to domain.Report.
func FromProtoReport(pb *interviewpb.SessionReport, raw []byte) domain.Report {
	skills := make([]domain.SkillReport, 0, len(pb.GetSkills()))
	for _, s := range pb.GetSkills() {
		nuggets := make([]domain.NuggetEvidence, 0, len(s.GetNuggets()))
		for _, n := range s.GetNuggets() {
			nuggets = append(nuggets, domain.NuggetEvidence{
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
		materials := make([]domain.ChunkRef, 0, len(s.GetStudyMaterials()))
		for _, c := range s.GetStudyMaterials() {
			materials = append(materials, domain.ChunkRef{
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
		skills = append(skills, domain.SkillReport{
			SkillID:   s.GetSkillId(),
			SkillName: s.GetSkillName(),
			Score: domain.SkillScore{
				Mean:    s.GetScore().GetMean(),
				CILower: s.GetScore().GetCiLower(),
				CIUpper: s.GetScore().GetCiUpper(),
				Alpha:   s.GetScore().GetAlpha(),
				Beta:    s.GetScore().GetBeta(),
			},
			Nuggets:        nuggets,
			StudyMaterials: materials,
			TurnsAsked:     s.GetTurnsAsked(),
		})
	}
	outOfKB := make([]domain.SkillRef, 0, len(pb.GetOutOfKbSkills()))
	for _, sk := range pb.GetOutOfKbSkills() {
		outOfKB = append(outOfKB, domain.SkillRef{SkillID: sk.GetSkillId(), Name: sk.GetName()})
	}
	rep := domain.Report{
		SessionID:        pb.GetSessionId(),
		Status:           domain.SessionStatus(pb.GetStatus()),
		TargetLevel:      domain.SkillLevel(pb.GetTargetLevel()),
		OverallScore:     pb.GetOverallScore(),
		Skills:           skills,
		OutOfKBSkills:    outOfKB,
		UserAdvice:       pb.GetUserAdvice(),
		RecruiterSummary: pb.GetRecruiterSummary(),
		AdminNotes:       pb.GetAdminNotes(),
		Disclaimer:       pb.GetDisclaimer(),
		Payload:          raw,
	}
	if pb.GetStartedAt() != nil {
		rep.StartedAt = pb.GetStartedAt().AsTime().UTC()
	}
	if pb.GetCompletedAt() != nil {
		rep.CompletedAt = pb.GetCompletedAt().AsTime().UTC()
	}
	return rep
}

// ToProtoReportRecord converts domain.ReportRecord to *aipb.ReportRecord.
func ToProtoReportRecord(r domain.ReportRecord) *aipb.ReportRecord {
	skills := make([]*commonpb.SkillReport, 0, len(r.Skills))
	for _, s := range r.Skills {
		nuggets := make([]*commonpb.NuggetEvidence, 0, len(s.Nuggets))
		for _, n := range s.Nuggets {
			nuggets = append(nuggets, &commonpb.NuggetEvidence{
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
		materials := make([]*commonpb.ChunkRef, 0, len(s.StudyMaterials))
		for _, c := range s.StudyMaterials {
			materials = append(materials, &commonpb.ChunkRef{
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
		skills = append(skills, &commonpb.SkillReport{
			SkillId:   s.SkillID,
			SkillName: s.SkillName,
			Score: &commonpb.SkillScore{
				Mean:    s.Score.Mean,
				CiLower: s.Score.CILower,
				CiUpper: s.Score.CIUpper,
				Alpha:   s.Score.Alpha,
				Beta:    s.Score.Beta,
			},
			Nuggets:        nuggets,
			StudyMaterials: materials,
			TurnsAsked:     s.TurnsAsked,
		})
	}
	outOfKB := make([]*commonpb.SkillRef, 0, len(r.OutOfKBSkills))
	for _, sk := range r.OutOfKBSkills {
		outOfKB = append(outOfKB, &commonpb.SkillRef{SkillId: sk.SkillID, Name: sk.Name})
	}
	return &aipb.ReportRecord{
		SessionId:        r.SessionID,
		OverallScore:     r.OverallScore,
		JdFitScore:       r.JDFitScore,
		SkillReports:     skills,
		OutOfKbSkills:    outOfKB,
		Strengths:        append([]string(nil), r.Strengths...),
		CvContradictions: append([]string(nil), r.CVContradictions...),
		TotalTurns:       r.TotalTurns,
		UserAdvice:       r.UserAdvice,
		RecruiterSummary: r.RecruiterSummary,
		AdminNotes:       r.AdminNotes,
		Disclaimer:       r.Disclaimer,
		Trace:            append([]string(nil), r.Trace...),
	}
}

// FromProtoReportRecord converts *aipb.ReportRecord to domain.ReportRecord.
func FromProtoReportRecord(pb *aipb.ReportRecord) domain.ReportRecord {
	skills := make([]domain.SkillReport, 0, len(pb.GetSkillReports()))
	for _, s := range pb.GetSkillReports() {
		nuggets := make([]domain.NuggetEvidence, 0, len(s.GetNuggets()))
		for _, n := range s.GetNuggets() {
			nuggets = append(nuggets, domain.NuggetEvidence{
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
		materials := make([]domain.ChunkRef, 0, len(s.GetStudyMaterials()))
		for _, c := range s.GetStudyMaterials() {
			materials = append(materials, domain.ChunkRef{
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
		skills = append(skills, domain.SkillReport{
			SkillID:   s.GetSkillId(),
			SkillName: s.GetSkillName(),
			Score: domain.SkillScore{
				Mean:    s.GetScore().GetMean(),
				CILower: s.GetScore().GetCiLower(),
				CIUpper: s.GetScore().GetCiUpper(),
				Alpha:   s.GetScore().GetAlpha(),
				Beta:    s.GetScore().GetBeta(),
			},
			Nuggets:        nuggets,
			StudyMaterials: materials,
			TurnsAsked:     s.GetTurnsAsked(),
		})
	}
	outOfKB := make([]domain.SkillRef, 0, len(pb.GetOutOfKbSkills()))
	for _, sk := range pb.GetOutOfKbSkills() {
		outOfKB = append(outOfKB, domain.SkillRef{SkillID: sk.GetSkillId(), Name: sk.GetName()})
	}
	return domain.ReportRecord{
		SessionID:        pb.GetSessionId(),
		OverallScore:     pb.GetOverallScore(),
		JDFitScore:       pb.GetJdFitScore(),
		Skills:           skills,
		OutOfKBSkills:    outOfKB,
		Strengths:        append([]string(nil), pb.GetStrengths()...),
		CVContradictions: append([]string(nil), pb.GetCvContradictions()...),
		TotalTurns:       pb.GetTotalTurns(),
		UserAdvice:       pb.GetUserAdvice(),
		RecruiterSummary: pb.GetRecruiterSummary(),
		AdminNotes:       pb.GetAdminNotes(),
		Disclaimer:       pb.GetDisclaimer(),
		Trace:            append([]string(nil), pb.GetTrace()...),
	}
}
