// Package grpcutil holds client-side gRPC helpers shared by the Identity, AI, and CV adapters.
package grpcutil

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/observability"
)

// Dial creates a lazily-connecting gRPC client. With useTLS the system roots
// verify the server certificate; otherwise the link is plaintext (internal network only).
// Every call forwards the caller's trace id (W3C traceparent) and, when present,
// the caller's bearer JWT in the authorization metadata header.
func Dial(target string, useTLS bool) (*grpc.ClientConn, error) {
	creds := insecure.NewCredentials()
	if useTLS {
		creds = credentials.NewClientTLSFromCert(nil, "")
	}
	conn, err := grpc.NewClient(target,
		grpc.WithTransportCredentials(creds),
		grpc.WithChainUnaryInterceptor(unaryForward),
		grpc.WithChainStreamInterceptor(streamForward),
	)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", target, err)
	}
	return conn, nil
}

// DialWithoutAuthForward creates a gRPC client that forwards traceparent only
// (used for public Identity RPCs like GetJwks and IssueServiceToken).
func DialWithoutAuthForward(target string, useTLS bool) (*grpc.ClientConn, error) {
	creds := insecure.NewCredentials()
	if useTLS {
		creds = credentials.NewClientTLSFromCert(nil, "")
	}
	conn, err := grpc.NewClient(target,
		grpc.WithTransportCredentials(creds),
		grpc.WithChainUnaryInterceptor(unaryTraceOnly),
		grpc.WithChainStreamInterceptor(streamTraceOnly),
	)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", target, err)
	}
	return conn, nil
}

func withForwardMetadata(ctx context.Context, forwardAuth bool) context.Context {
	var pairs []string
	if id := observability.TraceID(ctx); id != "" {
		pairs = append(pairs, "traceparent", observability.Traceparent(id))
	}
	if forwardAuth {
		if tok := application.RawTokenFrom(ctx); tok != "" {
			pairs = append(pairs, "authorization", "Bearer "+tok)
		}
	}
	if len(pairs) == 0 {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, pairs...)
}

func unaryForward(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	return invoker(withForwardMetadata(ctx, true), method, req, reply, cc, opts...)
}

func streamForward(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	return streamer(withForwardMetadata(ctx, true), desc, cc, method, opts...)
}

func unaryTraceOnly(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	return invoker(withForwardMetadata(ctx, false), method, req, reply, cc, opts...)
}

func streamTraceOnly(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	return streamer(withForwardMetadata(ctx, false), desc, cc, method, opts...)
}
