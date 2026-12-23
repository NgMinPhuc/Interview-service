package grpcapi

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
	"github.com/NgMinPhuc/Interview-service/internal/observability"
)

// publicMethods skip authentication (health probes only).
var publicMethods = map[string]bool{
	"/grpc.health.v1.Health/Check": true,
	"/grpc.health.v1.Health/Watch": true,
}

// traceContext takes the trace id from traceparent or generates one.
func traceContext(ctx context.Context) context.Context {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		for _, h := range md.Get("traceparent") {
			if id, ok := observability.ParseTraceparent(h); ok {
				return observability.WithTraceID(ctx, id)
			}
		}
	}
	return observability.WithTraceID(ctx, observability.NewTraceID())
}

// accessLog logs a finished call once (no token, no request body) and returns
// the client-facing status error. The server-side cause is logged for warnings
// and errors only; it is never sent to the client.
func accessLog(ctx context.Context, log *slog.Logger, method string, start time.Time, err error) error {
	out := toStatus(ctx, err)
	code := status.Code(out)
	attrs := []any{"method", method, "code", code.String(), "duration_ms", time.Since(start).Milliseconds()}
	if code != codes.OK {
		attrs = append(attrs, "reason", reasonOf(out))
		if logLevel(code) >= slog.LevelWarn && err != nil {
			attrs = append(attrs, "error", err.Error())
		}
	}
	log.Log(ctx, logLevel(code), "rpc", attrs...)
	return out
}

func reasonOf(err error) string {
	if st, ok := status.FromError(err); ok {
		for _, d := range st.Details() {
			if info, ok := d.(*errdetails.ErrorInfo); ok {
				return info.GetReason()
			}
		}
	}
	return "UNKNOWN"
}

// UnaryInterceptors returns the chain: logging (outermost, maps errors), recovery, auth.
func UnaryInterceptors(log *slog.Logger, auth *application.Authenticator) []grpc.UnaryServerInterceptor {
	logging := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		ctx = traceContext(ctx)
		start := time.Now()
		resp, err := h(ctx, req)
		return resp, accessLog(ctx, log, info.FullMethod, start, err)
	}
	recovery := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				err = recovered(ctx, log, info.FullMethod, r)
			}
		}()
		return h(ctx, req)
	}
	authn := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		if !publicMethods[info.FullMethod] {
			var err error
			if ctx, err = authenticate(ctx, auth); err != nil {
				return nil, err
			}
		}
		return h(ctx, req)
	}
	validate := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		if msg, ok := req.(proto.Message); ok {
			if err := rejectNULStrings(msg.ProtoReflect()); err != nil {
				return nil, err
			}
		}
		return h(ctx, req)
	}
	return []grpc.UnaryServerInterceptor{logging, recovery, authn, validate}
}

// StreamInterceptors is the streaming counterpart; auth runs once when the stream opens.
func StreamInterceptors(log *slog.Logger, auth *application.Authenticator) []grpc.StreamServerInterceptor {
	logging := func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
		ctx := traceContext(ss.Context())
		start := time.Now()
		err := h(srv, &ctxStream{ServerStream: ss, ctx: ctx})
		return accessLog(ctx, log, info.FullMethod, start, err)
	}
	recovery := func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = recovered(ss.Context(), log, info.FullMethod, r)
			}
		}()
		return h(srv, ss)
	}
	authn := func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
		ctx := ss.Context()
		if !publicMethods[info.FullMethod] {
			var err error
			if ctx, err = authenticate(ctx, auth); err != nil {
				return err
			}
		}
		return h(srv, &ctxStream{ServerStream: ss, ctx: ctx})
	}
	return []grpc.StreamServerInterceptor{logging, recovery, authn}
}

type ctxStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *ctxStream) Context() context.Context { return s.ctx }

// authenticate validates the bearer token and puts the Principal in ctx. It
// fails closed: no header, bad token or no verdict all deny.
func authenticate(ctx context.Context, auth *application.Authenticator) (context.Context, error) {
	var header string
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get("authorization"); len(v) > 0 {
			header = v[0]
		}
	}
	p, err := auth.Authenticate(ctx, header)
	if err != nil {
		return ctx, err
	}
	return application.WithPrincipal(ctx, p), nil
}

// recovered logs the panic with its stack (the one place stacks are logged) and
// returns a generic internal error.
func recovered(ctx context.Context, log *slog.Logger, method string, r any) error {
	log.ErrorContext(ctx, "panic recovered", "method", method, "panic", strings.TrimSpace(fmt.Sprint(r)), "stack", string(debug.Stack()))
	return fmt.Errorf("panic in %s: %w", method, domain.ErrInternal)
}

// rejectNULStrings walks all populated fields of a protobuf message and rejects
// any string containing a NUL byte before any AI or database call.
func rejectNULStrings(m protoreflect.Message) error {
	var err error
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsList():
			list := v.List()
			for i := 0; i < list.Len(); i++ {
				if fd.Kind() == protoreflect.StringKind {
					if e := domain.ValidateNoNUL(string(fd.Name()), list.Get(i).String()); e != nil {
						err = e
						return false
					}
				} else if fd.Kind() == protoreflect.MessageKind {
					if e := rejectNULStrings(list.Get(i).Message()); e != nil {
						err = e
						return false
					}
				}
			}
		case fd.IsMap():
			v.Map().Range(func(k protoreflect.MapKey, mv protoreflect.Value) bool {
				if fd.MapKey().Kind() == protoreflect.StringKind {
					if e := domain.ValidateNoNUL(string(fd.Name()), k.String()); e != nil {
						err = e
						return false
					}
				}
				if fd.MapValue().Kind() == protoreflect.StringKind {
					if e := domain.ValidateNoNUL(string(fd.Name()), mv.String()); e != nil {
						err = e
						return false
					}
				} else if fd.MapValue().Kind() == protoreflect.MessageKind {
					if e := rejectNULStrings(mv.Message()); e != nil {
						err = e
						return false
					}
				}
				return true
			})
			return err == nil
		case fd.Kind() == protoreflect.StringKind:
			if e := domain.ValidateNoNUL(string(fd.Name()), v.String()); e != nil {
				err = e
				return false
			}
		case fd.Kind() == protoreflect.MessageKind:
			if e := rejectNULStrings(v.Message()); e != nil {
				err = e
				return false
			}
		}
		return true
	})
	return err
}
