// Package grpcapi implements the gRPC transport layer for interview.InterviewService.
package grpcapi

import (
	"context"

	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/NgMinPhuc/Interview-service/gen/proto/common"
	interviewpb "github.com/NgMinPhuc/Interview-service/gen/proto/interview"
	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// UseCases is the narrow application boundary consumed by the gRPC Handler.
type UseCases interface {
	StartSession(ctx context.Context, in application.StartSessionInput) (application.StartSessionResult, error)
	SubmitAnswer(ctx context.Context, in application.SubmitAnswerInput) (application.SubmitAnswerResult, error)
	EndSession(ctx context.Context, in application.EndSessionInput) (domain.Report, error)
	GetSession(ctx context.Context, sessionID string) (domain.Session, error)
	GetReport(ctx context.Context, sessionID string) (domain.Report, error)
	ListSessions(ctx context.Context, in application.ListSessionsInput) (application.ListSessionsResult, error)
	PurgeUser(ctx context.Context, userID string) (application.PurgeUserResult, error)
	AdminListSessions(ctx context.Context, in application.AdminListSessionsInput) (application.ListSessionsResult, error)
	AdminGetReport(ctx context.Context, in application.AdminGetReportInput) (application.AdminGetReportResult, error)
}

// Handler adapts interviewpb.InterviewServiceServer to UseCases.
type Handler struct {
	interviewpb.UnimplementedInterviewServiceServer
	uc UseCases
}

// NewHandler constructs a Handler.
func NewHandler(uc UseCases) *Handler {
	return &Handler{uc: uc}
}

func (h *Handler) StartSession(ctx context.Context, req *interviewpb.StartSessionRequest) (*interviewpb.StartSessionResponse, error) {
	res, err := h.uc.StartSession(ctx, application.StartSessionInput{
		CVID:      req.GetCvId(),
		JDID:      req.GetJdId(),
		TurnLimit: req.GetTurnLimit(),
	})
	if err != nil {
		return nil, err
	}
	return toProtoStartResponse(res), nil
}

func (h *Handler) SubmitAnswer(ctx context.Context, req *interviewpb.SubmitAnswerRequest) (*interviewpb.SubmitAnswerResponse, error) {
	res, err := h.uc.SubmitAnswer(ctx, application.SubmitAnswerInput{
		SessionID:  req.GetSessionId(),
		RequestID:  req.GetRequestId(),
		AnswerText: req.GetAnswerText(),
	})
	if err != nil {
		return nil, err
	}
	return toProtoSubmitResponse(res), nil
}

func (h *Handler) EndSession(ctx context.Context, req *interviewpb.EndSessionRequest) (*interviewpb.EndSessionResponse, error) {
	rep, err := h.uc.EndSession(ctx, application.EndSessionInput{
		SessionID: req.GetSessionId(),
		Reason:    req.GetReason(),
	})
	if err != nil {
		return nil, err
	}
	return &interviewpb.EndSessionResponse{Report: toProtoSessionReport(rep)}, nil
}

func (h *Handler) GetSession(ctx context.Context, req *interviewpb.GetSessionRequest) (*interviewpb.GetSessionResponse, error) {
	sess, err := h.uc.GetSession(ctx, req.GetSessionId())
	if err != nil {
		return nil, err
	}
	return toProtoGetSessionResponse(sess), nil
}

func (h *Handler) GetReport(ctx context.Context, req *interviewpb.GetReportRequest) (*interviewpb.GetReportResponse, error) {
	rep, err := h.uc.GetReport(ctx, req.GetSessionId())
	if err != nil {
		return nil, err
	}
	return &interviewpb.GetReportResponse{Report: toProtoSessionReport(rep)}, nil
}

func (h *Handler) ListSessions(ctx context.Context, req *interviewpb.ListSessionsRequest) (*interviewpb.ListSessionsResponse, error) {
	var statusFilter *domain.SessionStatus
	if req.StatusFilter != nil {
		st := domain.SessionStatus(req.GetStatusFilter())
		statusFilter = &st
	}
	res, err := h.uc.ListSessions(ctx, application.ListSessionsInput{
		PageSize:     req.GetPage().GetPageSize(),
		PageToken:    req.GetPage().GetPageToken(),
		StatusFilter: statusFilter,
	})
	if err != nil {
		return nil, err
	}
	summaries := make([]*interviewpb.SessionSummary, 0, len(res.Sessions))
	for _, s := range res.Sessions {
		summaries = append(summaries, toProtoSessionSummary(s))
	}
	return &interviewpb.ListSessionsResponse{
		Sessions: summaries,
		Page: &commonpb.PageResponse{
			NextPageToken: res.NextPageToken,
			TotalSize:     res.TotalSize,
		},
	}, nil
}

func (h *Handler) PurgeUser(ctx context.Context, req *interviewpb.PurgeUserRequest) (*interviewpb.PurgeUserResponse, error) {
	res, err := h.uc.PurgeUser(ctx, req.GetUserId())
	if err != nil {
		return nil, err
	}
	return &interviewpb.PurgeUserResponse{
		DeletedSessions: res.DeletedSessions,
		PurgedAt:        timestamppb.New(res.PurgedAt),
	}, nil
}

func (h *Handler) AdminListSessions(ctx context.Context, req *interviewpb.AdminListSessionsRequest) (*interviewpb.AdminListSessionsResponse, error) {
	var statusFilter *domain.SessionStatus
	if req.StatusFilter != nil {
		st := domain.SessionStatus(req.GetStatusFilter())
		statusFilter = &st
	}
	res, err := h.uc.AdminListSessions(ctx, application.AdminListSessionsInput{
		UserID:       req.GetUserId(),
		PageSize:     req.GetPage().GetPageSize(),
		PageToken:    req.GetPage().GetPageToken(),
		StatusFilter: statusFilter,
	})
	if err != nil {
		return nil, err
	}
	summaries := make([]*interviewpb.SessionSummary, 0, len(res.Sessions))
	for _, s := range res.Sessions {
		summaries = append(summaries, toProtoSessionSummary(s))
	}
	return &interviewpb.AdminListSessionsResponse{
		Sessions: summaries,
		Page: &commonpb.PageResponse{
			NextPageToken: res.NextPageToken,
			TotalSize:     res.TotalSize,
		},
	}, nil
}

func (h *Handler) AdminGetReport(ctx context.Context, req *interviewpb.AdminGetReportRequest) (*interviewpb.AdminGetReportResponse, error) {
	res, err := h.uc.AdminGetReport(ctx, application.AdminGetReportInput{
		SessionID: req.GetSessionId(),
		View:      domain.ReportView(req.GetView()),
	})
	if err != nil {
		return nil, err
	}
	return &interviewpb.AdminGetReportResponse{
		Report: toProtoSessionReport(res.Report),
		View:   interviewpb.ReportView(res.View),
	}, nil
}
