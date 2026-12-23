package grpcclient

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

func TestMapAIErrorCanceled(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	grpcCanceled := status.Error(codes.Canceled, "context canceled")

	t.Run("caller canceled maps to context.Canceled", func(t *testing.T) {
		err := mapAIError(canceledCtx, "ConductTurn", grpcCanceled)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected errors.Is(err, context.Canceled), got %v", err)
		}
		if errors.Is(err, domain.ErrAIFailed) {
			t.Fatalf("did not expect ErrAIFailed when caller canceled, got %v", err)
		}
	})

	t.Run("upstream canceled with active caller stays ErrAIFailed", func(t *testing.T) {
		err := mapAIError(context.Background(), "ConductTurn", grpcCanceled)
		if !errors.Is(err, domain.ErrAIFailed) {
			t.Fatalf("expected ErrAIFailed when AI canceled, got %v", err)
		}
		if errors.Is(err, context.Canceled) {
			t.Fatalf("did not expect context.Canceled when caller ctx is active, got %v", err)
		}
	})
}
