package grpcapi

import (
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	interviewpb "github.com/NgMinPhuc/Interview-service/gen/proto/interview"
	"github.com/NgMinPhuc/Interview-service/internal/application"
)

// maxRecvBytes bounds a single incoming gRPC message (1 MiB).
const maxRecvBytes = 1 << 20

// NewServer builds the gRPC server with logging/recovery/auth interceptors,
// interview.InterviewService, grpc.health.v1, and server reflection.
func NewServer(uc UseCases, auth *application.Authenticator, log *slog.Logger) (*grpc.Server, *health.Server) {
	srv := grpc.NewServer(
		grpc.MaxRecvMsgSize(maxRecvBytes),
		grpc.ChainUnaryInterceptor(UnaryInterceptors(log, auth)...),
		grpc.ChainStreamInterceptor(StreamInterceptors(log, auth)...),
	)
	interviewpb.RegisterInterviewServiceServer(srv, NewHandler(uc))
	hs := health.NewServer()
	healthpb.RegisterHealthServer(srv, hs)
	reflection.Register(srv)
	return srv, hs
}
