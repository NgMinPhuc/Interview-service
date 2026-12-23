package grpcclient

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

func TestMapCVErrorCanceled(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	grpcCanceled := status.Error(codes.Canceled, "context canceled")

	t.Run("GetProfile caller canceled maps to context.Canceled", func(t *testing.T) {
		err := mapCVError(canceledCtx, "GetProfile", grpcCanceled)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if errors.Is(err, domain.ErrCVUnavailable) {
			t.Fatalf("did not expect ErrCVUnavailable when caller canceled, got %v", err)
		}
	})

	t.Run("GetProfile upstream canceled stays ErrCVUnavailable", func(t *testing.T) {
		err := mapCVError(context.Background(), "GetProfile", grpcCanceled)
		if !errors.Is(err, domain.ErrCVUnavailable) {
			t.Fatalf("expected ErrCVUnavailable, got %v", err)
		}
		if errors.Is(err, context.Canceled) {
			t.Fatalf("did not expect context.Canceled when caller ctx is active, got %v", err)
		}
	})

	t.Run("PushSessionEvidence caller canceled maps to context.Canceled", func(t *testing.T) {
		err := mapCVPushError(canceledCtx, grpcCanceled)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if errors.Is(err, domain.ErrCVUnavailable) {
			t.Fatalf("did not expect ErrCVUnavailable when caller canceled, got %v", err)
		}
	})

	t.Run("PushSessionEvidence upstream canceled stays ErrCVUnavailable", func(t *testing.T) {
		err := mapCVPushError(context.Background(), grpcCanceled)
		if !errors.Is(err, domain.ErrCVUnavailable) {
			t.Fatalf("expected ErrCVUnavailable, got %v", err)
		}
		if errors.Is(err, context.Canceled) {
			t.Fatalf("did not expect context.Canceled when caller ctx is active, got %v", err)
		}
	})
}

func TestMapCVErrorInvalidArgument(t *testing.T) {
	grpcInvalid := status.Error(codes.InvalidArgument, "bad cv_id")
	err := mapCVError(context.Background(), "GetProfile", grpcInvalid)
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument, got %v", err)
	}
	if errors.Is(err, domain.ErrCVUnavailable) {
		t.Fatalf("CV INVALID_ARGUMENT must not become ErrCVUnavailable: %v", err)
	}

	pushErr := mapCVPushError(context.Background(), grpcInvalid)
	if !errors.Is(pushErr, domain.ErrCVRejected) || !errors.Is(pushErr, domain.ErrInvalidArgument) {
		t.Fatalf("expected ErrCVRejected + ErrInvalidArgument for push, got %v", pushErr)
	}
}
