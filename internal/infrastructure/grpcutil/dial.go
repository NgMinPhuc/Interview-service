// Package grpcutil holds client-side gRPC helpers shared by the Identity, AI, and CV adapters.
package grpcutil

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/resolver/dns"
	"google.golang.org/grpc/status"

	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/observability"
)

// Dial creates a lazily-connecting gRPC client. With useTLS the system roots
// verify the server certificate; otherwise the link is plaintext (internal network only).
// Every call forwards the caller's trace id (W3C traceparent) and, when present,
// the caller's bearer JWT in the authorization metadata header.
func Dial(target string, useTLS bool) (*grpc.ClientConn, error) {
	return dial(target, useTLS, unaryForward, streamForward)
}

// DialWithoutAuthForward creates a gRPC client that forwards traceparent only
// (used for public Identity RPCs like GetJwks and IssueServiceToken).
func DialWithoutAuthForward(target string, useTLS bool) (*grpc.ClientConn, error) {
	return dial(target, useTLS, unaryTraceOnly, streamTraceOnly)
}

// DialWithServiceToken creates a gRPC client that authenticates every call with
// a cached SERVICE token from tokens (falling back to caller token forwarding
// when tokens is nil). On Unauthenticated, the cached token is invalidated and
// the unary call is retried once with a fresh token.
func DialWithServiceToken(target string, useTLS bool, tokens application.ServiceTokenProvider) (*grpc.ClientConn, error) {
	if tokens == nil {
		return Dial(target, useTLS)
	}
	return dial(target, useTLS, unaryServiceToken(tokens), streamServiceToken(tokens))
}

func dial(target string, useTLS bool, unary grpc.UnaryClientInterceptor, stream grpc.StreamClientInterceptor) (*grpc.ClientConn, error) {
	creds := insecure.NewCredentials()
	if useTLS {
		creds = credentials.NewClientTLSFromCert(nil, "")
	}
	conn, err := grpc.NewClient(target,
		grpc.WithTransportCredentials(creds),
		grpc.WithConnectParams(reconnectParams),
		grpc.WithChainUnaryInterceptor(unary),
		grpc.WithChainStreamInterceptor(stream),
	)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", target, err)
	}
	return conn, nil
}

// reconnectParams caps the retry delay: gRPC's default grows to 2 minutes, which kept sessions
// failing long after a redeployed peer was healthy again.
var reconnectParams = grpc.ConnectParams{
	Backoff: backoff.Config{
		BaseDelay:  500 * time.Millisecond,
		Multiplier: 1.6,
		Jitter:     0.2,
		MaxDelay:   5 * time.Second,
	},
	MinConnectTimeout: 5 * time.Second,
}

// A redeployed peer gets a new container address, so names must be looked up again soon
// after a failure (default: 30 s apart).
func init() { dns.SetMinResolutionInterval(5 * time.Second) }

func withServiceTokenMetadata(ctx context.Context, token string) context.Context {
	var md metadata.MD
	if existing, ok := metadata.FromOutgoingContext(ctx); ok {
		md = existing.Copy()
	} else {
		md = metadata.New(nil)
	}
	if id := observability.TraceID(ctx); id != "" {
		md.Set("traceparent", observability.Traceparent(id))
	}
	md.Set("authorization", "Bearer "+token)
	return metadata.NewOutgoingContext(ctx, md)
}

func unaryServiceToken(tokens application.ServiceTokenProvider) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		tok, err := tokens.ServiceToken(ctx)
		if err != nil {
			return err
		}
		err = invoker(withServiceTokenMetadata(ctx, tok), method, req, reply, cc, opts...)
		if status.Code(err) == codes.Unauthenticated {
			tokens.Invalidate()
			if fresh, ferr := tokens.ServiceToken(ctx); ferr == nil {
				return invoker(withServiceTokenMetadata(ctx, fresh), method, req, reply, cc, opts...)
			}
		}
		return err
	}
}

func streamServiceToken(tokens application.ServiceTokenProvider) grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		tok, err := tokens.ServiceToken(ctx)
		if err != nil {
			return nil, err
		}
		return streamer(withServiceTokenMetadata(ctx, tok), desc, cc, method, opts...)
	}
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
