package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// Options configures timeouts and retry parameters for the application Service.
type Options struct {
	InitTimeout                       time.Duration
	TurnTimeout                       time.Duration
	ReportTimeout                     time.Duration
	CVTimeout                         time.Duration
	EvidenceRetryInterval             time.Duration
	DefaultMaxTurns                   int32
	EvidenceMaxAttempts               int           // push attempts before abandoning (default 8)
	EvidenceBackoffBase               time.Duration // delay after the 1st failure (default 30s); doubles each attempt
	EvidenceBackoffMax                time.Duration // cap on the delay before jitter (default 1h)
	EvidenceBatchSize                 int           // sessions per worker tick (default 50)
	AllowUnauthenticatedEvidenceRetry bool          // true only when CV_FAKE=true in dev
}

// DefaultOptions returns sensible production defaults.
func DefaultOptions() Options {
	return Options{
		InitTimeout:           15 * time.Second,
		TurnTimeout:           30 * time.Second,
		ReportTimeout:         30 * time.Second,
		CVTimeout:             10 * time.Second,
		EvidenceRetryInterval: 30 * time.Second,
		DefaultMaxTurns:       0, // 0 delegates to AI policy default (15 turns)
		EvidenceMaxAttempts:   8,
		EvidenceBackoffBase:   30 * time.Second,
		EvidenceBackoffMax:    time.Hour,
		EvidenceBatchSize:     50,
	}
}

// Deps bundles the ports required by Service.
type Deps struct {
	Repo          SessionRepo
	AI            AIClient
	CV            CVClient
	ServiceTokens ServiceTokenProvider // optional; used by background evidence retry worker
	ReportCodec   ReportCodec          // optional; encodes Report.Payload
	Clock         Clock
	Rand          Rand // optional; retry jitter; nil = no jitter
	IDs           IDGenerator
	Logger        *slog.Logger
}

// Service implements all 7 InterviewService use cases plus background evidence retry.
type Service struct {
	repo             SessionRepo
	ai               AIClient
	cv               CVClient
	serviceTokens    ServiceTokenProvider
	reportCodec      ReportCodec
	clock            Clock
	rand             Rand
	ids              IDGenerator
	log              *slog.Logger
	noProviderLogged atomic.Bool // log the missing-provider ERROR once per process
	sessionLocks     *sessionLocker
	opt              Options
}

// NewService validates dependencies and constructs a Service.
func NewService(d Deps, opt Options) (*Service, error) {
	if d.Repo == nil {
		return nil, errors.New("application: Repo is required")
	}
	if d.AI == nil {
		return nil, errors.New("application: AI client is required")
	}
	if d.CV == nil {
		return nil, errors.New("application: CV client is required")
	}
	if d.Clock == nil {
		return nil, errors.New("application: Clock is required")
	}
	if d.IDs == nil {
		return nil, errors.New("application: IDGenerator is required")
	}
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	if opt.InitTimeout <= 0 {
		opt.InitTimeout = DefaultOptions().InitTimeout
	}
	if opt.TurnTimeout <= 0 {
		opt.TurnTimeout = DefaultOptions().TurnTimeout
	}
	if opt.ReportTimeout <= 0 {
		opt.ReportTimeout = DefaultOptions().ReportTimeout
	}
	if opt.CVTimeout <= 0 {
		opt.CVTimeout = DefaultOptions().CVTimeout
	}
	if opt.EvidenceRetryInterval <= 0 {
		opt.EvidenceRetryInterval = DefaultOptions().EvidenceRetryInterval
	}
	if opt.EvidenceMaxAttempts <= 0 {
		opt.EvidenceMaxAttempts = DefaultOptions().EvidenceMaxAttempts
	}
	if opt.EvidenceBackoffBase <= 0 {
		opt.EvidenceBackoffBase = DefaultOptions().EvidenceBackoffBase
	}
	if opt.EvidenceBackoffMax <= 0 {
		opt.EvidenceBackoffMax = DefaultOptions().EvidenceBackoffMax
	}
	if opt.EvidenceBatchSize <= 0 {
		opt.EvidenceBatchSize = DefaultOptions().EvidenceBatchSize
	}
	return &Service{
		repo:          d.Repo,
		ai:            d.AI,
		cv:            d.CV,
		serviceTokens: d.ServiceTokens,
		reportCodec:   d.ReportCodec,
		clock:         d.Clock,
		rand:          d.Rand,
		ids:           d.IDs,
		log:           log,
		sessionLocks:  newSessionLocker(),
		opt:           opt,
	}, nil
}

func requirePrincipal(ctx context.Context) (Principal, error) {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return Principal{}, domain.ErrUnauthenticated
	}
	return p, nil
}

func (s *Service) loadOwnedSession(ctx context.Context, sessionID string) (domain.Session, Principal, error) {
	p, err := requirePrincipal(ctx)
	if err != nil {
		return domain.Session{}, Principal{}, err
	}
	if err := domain.ValidateID("session_id", sessionID); err != nil {
		return domain.Session{}, Principal{}, err
	}
	sess, err := s.repo.GetSession(ctx, sessionID)
	if err != nil {
		return domain.Session{}, Principal{}, fmt.Errorf("get session: %w", err)
	}
	if !sess.OwnedBy(p.UserID) {
		s.log.InfoContext(ctx, "session ownership denied", "session_id", sessionID)
		return domain.Session{}, Principal{}, fmt.Errorf("get session: %w", domain.ErrSessionNotFound)
	}
	return sess, p, nil
}
