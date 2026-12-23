// Command interview is the composition root of the Interview service: it reads
// configuration, runs optional migrations, wires adapters into use cases, and
// serves gRPC.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	identitypb "github.com/NgMinPhuc/Interview-service/gen/proto/identity"
	grpcapi "github.com/NgMinPhuc/Interview-service/internal/api/grpc"
	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/config"
	aifake "github.com/NgMinPhuc/Interview-service/internal/infrastructure/ai/fake"
	aigrpc "github.com/NgMinPhuc/Interview-service/internal/infrastructure/ai/grpcclient"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/auth"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/codec"
	cvfake "github.com/NgMinPhuc/Interview-service/internal/infrastructure/cv/fake"
	cvgrpc "github.com/NgMinPhuc/Interview-service/internal/infrastructure/cv/grpcclient"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/grpcutil"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/memory"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/postgres"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/system"
	"github.com/NgMinPhuc/Interview-service/internal/observability"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "interview:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "healthcheck" {
		return runHealthcheck()
	}

	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	log := observability.NewLogger(
		slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}),
		cfg.ServiceName,
		cfg.Env,
	)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	autoMigrate := cfg.AutoMigrate
	if len(args) > 0 && args[0] == "--migrate" {
		autoMigrate = true
		args = args[1:]
	}

	if len(args) > 0 && args[0] == "migrate" {
		if cfg.DatabaseURL == "" {
			return fmt.Errorf("DATABASE_URL is required for migrate")
		}
		pool, err := postgres.Open(ctx, cfg.DatabaseURL, postgres.Options{MaxConns: cfg.DBMaxConns, StatementTimeout: 30 * time.Second})
		if err != nil {
			return fmt.Errorf("connect database: %w", err)
		}
		defer pool.Close()
		action := "up"
		if len(args) > 1 {
			action = args[1]
		}
		return postgres.Migrate(ctx, pool, action, os.Stdout)
	}
	if len(args) > 0 {
		return fmt.Errorf("unknown command %q (supported: migrate [up|down|status], --migrate, healthcheck)", args[0])
	}

	var (
		repo    application.SessionRepo
		closers []func()
	)
	defer func() {
		for i := len(closers) - 1; i >= 0; i-- {
			closers[i]()
		}
	}()

	if cfg.DatabaseURL != "" {
		pool, err := postgres.Open(ctx, cfg.DatabaseURL, postgres.Options{
			MaxConns:         cfg.DBMaxConns,
			StatementTimeout: 10 * time.Second,
		})
		if err != nil {
			return fmt.Errorf("connect database: %w", err)
		}
		closers = append(closers, pool.Close)
		if autoMigrate {
			if err := postgres.Migrate(ctx, pool, "up", os.Stdout); err != nil {
				return fmt.Errorf("auto-migrate: %w", err)
			}
		}
		var repoOpts []postgres.RepoOption
		if len(cfg.EncryptionKey) > 0 {
			cipher, err := postgres.NewStateCipher(cfg.EncryptionKey)
			if err != nil {
				return fmt.Errorf("init state cipher: %w", err)
			}
			repoOpts = append(repoOpts, postgres.WithStateCipher(cipher))
		} else {
			log.Warn("INTERVIEW_ENCRYPTION_KEY not set; session state will be stored unencrypted")
		}
		repo = postgres.NewRepo(pool, repoOpts...)
	} else {
		log.Warn("DATABASE_URL not set; using in-memory repository (development only)")
		repo = memory.NewRepo()
	}

	return serve(ctx, cfg, log, repo, &closers)
}

func serve(ctx context.Context, cfg config.Config, log *slog.Logger, repo application.SessionRepo, closers *[]func()) error {
	verifier, svcTokens, err := buildAuth(cfg, log, closers)
	if err != nil {
		return err
	}
	aiClient, err := buildAI(cfg, svcTokens, log, closers)
	if err != nil {
		return err
	}
	cvClient, err := buildCV(cfg, log, closers)
	if err != nil {
		return err
	}

	opt := application.DefaultOptions()
	opt.InitTimeout = cfg.AIInitTimeout
	opt.TurnTimeout = cfg.AITurnTimeout
	opt.ReportTimeout = cfg.AIRepTimeout
	opt.CVTimeout = cfg.CVTimeout
	opt.EvidenceRetryInterval = cfg.EvidenceRetryInterval
	opt.AllowUnauthenticatedEvidenceRetry = cfg.CVFake

	svc, err := application.NewService(application.Deps{
		Repo:          repo,
		AI:            aiClient,
		CV:            cvClient,
		ServiceTokens: svcTokens,
		ReportCodec:   codec.ProtoReportCodec{},
		Clock:         system.Clock{},
		Rand:          system.Rand{},
		IDs:           system.UUIDGenerator{},
		Logger:        log,
	}, opt)
	if err != nil {
		return err
	}

	srv, health := grpcapi.NewServer(svc, application.NewAuthenticator(verifier), log)
	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.GRPCAddr, err)
	}
	health.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	var workerWG sync.WaitGroup
	workerWG.Add(1)
	go func() {
		defer workerWG.Done()
		svc.RunEvidenceWorker(workerCtx)
	}()

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(lis) }()
	log.Info("interview service listening",
		"addr", lis.Addr().String(),
		"ai_fake", cfg.AIFake,
		"cv_fake", cfg.CVFake,
		"auth_fake", cfg.AuthFake,
		"db", cfg.DatabaseURL != "",
	)

	select {
	case err := <-serveErr:
		cancelWorker()
		workerWG.Wait()
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	log.Info("shutting down")
	health.Shutdown()
	cancelWorker()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-shutdownCtx.Done():
		log.Warn("graceful stop timed out; forcing")
		srv.Stop()
		<-stopped
	}
	workerWG.Wait()
	return nil
}

func buildAI(cfg config.Config, svcTokens application.ServiceTokenProvider, log *slog.Logger, closers *[]func()) (application.AIClient, error) {
	if cfg.AIFake {
		log.Warn("AI_FAKE=true: using deterministic fake AI adapter")
		return &aifake.Client{Delay: cfg.AIFakeDelay}, nil
	}
	conn, err := grpcutil.DialWithServiceToken(cfg.AIGRPCAddr, cfg.UpstreamTLS, svcTokens)
	if err != nil {
		return nil, err
	}
	*closers = append(*closers, func() { _ = conn.Close() })
	return aigrpc.New(conn), nil
}

func buildCV(cfg config.Config, log *slog.Logger, closers *[]func()) (application.CVClient, error) {
	if cfg.CVFake {
		log.Warn("CV_FAKE=true: using deterministic fake CV adapter")
		return &cvfake.Client{}, nil
	}
	conn, err := grpcutil.Dial(cfg.CVGRPCAddr, cfg.UpstreamTLS)
	if err != nil {
		return nil, err
	}
	*closers = append(*closers, func() { _ = conn.Close() })
	return cvgrpc.New(conn), nil
}

func buildAuth(cfg config.Config, log *slog.Logger, closers *[]func()) (application.JWTVerifier, application.ServiceTokenProvider, error) {
	if cfg.AuthFake {
		log.Warn("AUTH_FAKE=true: accepting dev:<user_id>[:<role>] tokens; development only")
		return auth.FakeVerifier{}, auth.FakeServiceTokenProvider{}, nil
	}
	conn, err := grpcutil.DialWithoutAuthForward(cfg.IdentityGRPCAddr, cfg.UpstreamTLS)
	if err != nil {
		return nil, nil, err
	}
	*closers = append(*closers, func() { _ = conn.Close() })
	idClient := identitypb.NewIdentityServiceClient(conn)
	verifier := auth.NewJWKSVerifier(auth.NewGRPCJWKSFetcher(idClient, cfg.IdentityTimeout), auth.JWKSVerifierOptions{
		ExpectedIssuer:   cfg.JWTIssuer,
		ExpectedAudience: cfg.JWTAudience,
	})
	var svcTokens application.ServiceTokenProvider
	if cfg.ServiceClientSecret != "" {
		svcTokens = auth.NewServiceTokenClient(idClient, cfg.ServiceClientID, cfg.ServiceClientSecret, nil, cfg.IdentityTimeout)
	}
	return verifier, svcTokens, nil
}

// runHealthcheck probes grpc.health.v1.Health/Check on localhost:<GRPC_PORT>.
func runHealthcheck() error {
	port := strings.TrimSpace(os.Getenv("GRPC_PORT"))
	if port == "" {
		port = "8102"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := grpc.NewClient("127.0.0.1:"+port, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	resp, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		return err
	}
	if resp.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		return fmt.Errorf("unhealthy status: %s", resp.GetStatus())
	}
	return nil
}
