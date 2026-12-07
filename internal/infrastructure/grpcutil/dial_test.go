package grpcutil

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type stubTokenProvider struct {
	tokens      []string
	idx         int
	invalidated int
	err         error
}

func (s *stubTokenProvider) ServiceToken(ctx context.Context) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	if s.idx >= len(s.tokens) {
		return s.tokens[len(s.tokens)-1], nil
	}
	tok := s.tokens[s.idx]
	s.idx++
	return tok, nil
}

func (s *stubTokenProvider) Invalidate() {
	s.invalidated++
}

func TestUnaryServiceTokenAttachesBearerAndOverridesUserToken(t *testing.T) {
	tp := &stubTokenProvider{tokens: []string{"svc-tok-1"}}
	interceptor := unaryServiceToken(tp)

	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer user-jwt")

	var gotAuth []string
	err := interceptor(ctx, "/ai.SessionService/InitSession", nil, nil, nil,
		func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, opts ...grpc.CallOption) error {
			md, _ := metadata.FromOutgoingContext(ctx)
			gotAuth = md.Get("authorization")
			return nil
		})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(gotAuth) != 1 || gotAuth[0] != "Bearer svc-tok-1" {
		t.Fatalf("got authorization %v, want [Bearer svc-tok-1]", gotAuth)
	}
}

func TestUnaryServiceTokenRetriesOnceOnUnauthenticated(t *testing.T) {
	tp := &stubTokenProvider{tokens: []string{"stale-tok", "fresh-tok"}}
	interceptor := unaryServiceToken(tp)

	var seen []string
	err := interceptor(context.Background(), "/ai.SessionService/InitSession", nil, nil, nil,
		func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, opts ...grpc.CallOption) error {
			md, _ := metadata.FromOutgoingContext(ctx)
			auth := md.Get("authorization")
			if len(auth) > 0 {
				seen = append(seen, auth[0])
			}
			if len(seen) == 1 {
				return status.Error(codes.Unauthenticated, "expired")
			}
			return nil
		})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tp.invalidated != 1 {
		t.Fatalf("invalidated = %d, want 1", tp.invalidated)
	}
	if len(seen) != 2 || seen[0] != "Bearer stale-tok" || seen[1] != "Bearer fresh-tok" {
		t.Fatalf("seen = %v, want [Bearer stale-tok Bearer fresh-tok]", seen)
	}
}

func TestUnaryServiceTokenPropagatesProviderError(t *testing.T) {
	want := errors.New("identity down")
	tp := &stubTokenProvider{err: want}
	interceptor := unaryServiceToken(tp)

	err := interceptor(context.Background(), "/ai.SessionService/InitSession", nil, nil, nil,
		func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, opts ...grpc.CallOption) error {
			t.Fatal("invoker should not be called")
			return nil
		})
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}
