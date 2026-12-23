package grpcapi

import (
	"context"
	"errors"
	"log/slog"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
	"github.com/NgMinPhuc/Interview-service/internal/observability"
)

// ErrorDomain is the ErrorInfo.domain of every error returned to clients.
const ErrorDomain = "interview"

// codeMap is the ONLY place domain error codes are mapped to gRPC status codes.
var codeMap = map[string]codes.Code{
	domain.CodeInvalidArgument:      codes.InvalidArgument,
	domain.CodeUnauthenticated:      codes.Unauthenticated,
	domain.CodeAuthUnavailable:      codes.Unavailable,
	domain.CodePermissionDenied:     codes.PermissionDenied,
	domain.CodeSessionNotFound:      codes.NotFound,
	domain.CodeReportNotFound:       codes.NotFound,
	domain.CodeReportNotReady:       codes.FailedPrecondition,
	domain.CodeStateConflict:        codes.Aborted,
	domain.CodeSessionCompleted:     codes.FailedPrecondition,
	domain.CodeNoQuestionsAvailable: codes.FailedPrecondition,
	domain.CodeAIUnavailable:        codes.Unavailable,
	domain.CodeAITimeout:            codes.DeadlineExceeded,
	domain.CodeAIResourceExhausted:  codes.ResourceExhausted,
	domain.CodeAIFailedPrecondition: codes.FailedPrecondition,
	domain.CodeAIFailed:             codes.Internal,
	domain.CodeCVUnavailable:        codes.Unavailable,
	domain.CodeCVNotFound:           codes.NotFound,
	domain.CodeUserPurged:           codes.FailedPrecondition,
	domain.CodeInternal:             codes.Internal,
}

// toStatus converts any error into a gRPC status error carrying ErrorInfo.
func toStatus(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var de *domain.Error
	if _, isStatus := status.FromError(err); isStatus && !errors.As(err, &de) {
		return err
	}
	code, reason, msg := codes.Internal, domain.CodeInternal, domain.ErrInternal.Message
	switch {
	case errors.As(err, &de):
		reason, msg = de.Code, de.Message
		if c, ok := codeMap[de.Code]; ok {
			code = c
		}
	case errors.Is(err, context.Canceled):
		code, reason, msg = codes.Canceled, "CANCELED", "request canceled"
	case errors.Is(err, context.DeadlineExceeded):
		code, reason, msg = codes.DeadlineExceeded, "DEADLINE_EXCEEDED", "deadline exceeded"
	}
	info := &errdetails.ErrorInfo{Reason: reason, Domain: ErrorDomain}
	if id := observability.TraceID(ctx); id != "" {
		info.Metadata = map[string]string{"trace_id": id}
	}
	st, derr := status.New(code, msg).WithDetails(info)
	if derr != nil {
		return status.Error(code, msg)
	}
	return st.Err()
}

func logLevel(c codes.Code) slog.Level {
	switch c {
	case codes.OK, codes.Canceled, codes.InvalidArgument, codes.NotFound, codes.FailedPrecondition, codes.Aborted:
		return slog.LevelInfo
	case codes.Internal, codes.Unknown, codes.DataLoss:
		return slog.LevelError
	default:
		return slog.LevelWarn
	}
}
