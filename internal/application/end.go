package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// EndSessionInput holds the request fields for EndSession.
type EndSessionInput struct {
	SessionID string
	Reason    string
}

// EndSession concludes an active session by calling AI BuildReport, persisting
// the report + COMPLETED status, and pushing nugget evidence to CV-service.
// If CV PushSessionEvidence fails, evidence_pending remains true for background retry.
func (s *Service) EndSession(ctx context.Context, in EndSessionInput) (domain.Report, error) {
	if _, err := requirePrincipal(ctx); err != nil {
		return domain.Report{}, err
	}
	if err := domain.ValidateID("session_id", in.SessionID); err != nil {
		return domain.Report{}, err
	}
	if err := domain.ValidateNoNUL("reason", in.Reason); err != nil {
		return domain.Report{}, err
	}

	release, err := s.sessionLocks.acquire(ctx, in.SessionID)
	if err != nil {
		return domain.Report{}, err
	}
	defer release()

	sess, _, err := s.loadOwnedSession(ctx, in.SessionID)
	if err != nil {
		return domain.Report{}, err
	}
	if sess.IsCompleted() {
		rep, err := s.repo.GetReport(ctx, sess.ID)
		if err != nil {
			return domain.Report{}, fmt.Errorf("get existing report: %w", err)
		}
		return rep.Project(domain.ReportViewUser), nil
	}
	return s.finalizeSession(ctx, sess)
}

func (s *Service) finalizeSession(ctx context.Context, sess domain.Session) (domain.Report, error) {
	aiCtx, cancelAI := context.WithTimeout(ctx, s.opt.ReportTimeout)
	defer cancelAI()
	aiResp, err := s.ai.BuildReport(aiCtx, AIBuildReportReq{State: sess.State})
	if err != nil {
		return domain.Report{}, fmt.Errorf("ai build report: %w", err)
	}

	now := s.clock.Now().UTC()
	skills := aiResp.Skills
	overallScore := aiResp.OverallScore
	outOfKB := aiResp.OutOfKBSkills
	if aiResp.Record != nil {
		if len(skills) == 0 {
			skills = aiResp.Record.Skills
		}
		if overallScore == 0 {
			overallScore = aiResp.Record.OverallScore
		}
		if len(outOfKB) == 0 {
			outOfKB = aiResp.Record.OutOfKBSkills
		}
	}
	if len(outOfKB) == 0 {
		outOfKB = sess.OutOfKBSkills
	}
	report := domain.Report{
		SessionID:     sess.ID,
		Status:        domain.SessionStatusCompleted,
		TargetLevel:   sess.TargetLevel,
		OverallScore:  overallScore,
		Skills:        skills,
		OutOfKBSkills: outOfKB,
		StartedAt:     sess.StartedAt,
		CompletedAt:   now,
		Record:        aiResp.Record,
		CreatedAt:     now,
	}
	if aiResp.Record != nil {
		report.UserAdvice = aiResp.Record.UserAdvice
		report.RecruiterSummary = aiResp.Record.RecruiterSummary
		report.AdminNotes = aiResp.Record.AdminNotes
		report.Disclaimer = aiResp.Record.Disclaimer
	}
	if s.reportCodec != nil {
		payload, err := s.reportCodec.MarshalReport(report)
		if err != nil {
			return domain.Report{}, fmt.Errorf("marshal report payload: %w", err)
		}
		report.Payload = payload
	}

	expectedVersion := sess.StateVersion
	sess.Status = domain.SessionStatusCompleted
	sess.OverallScore = report.OverallScore
	sess.CompletedAt = &now
	sess.CurrentQuestion = nil
	sess.EvidencePending = true
	// Lease the row so the worker does not push it while this request does.
	lease := now.Add(s.evidenceLease())
	sess.EvidenceNextAt = &lease
	sess.StateVersion++

	if err := s.repo.CompleteSessionWithReport(ctx, expectedVersion, sess, report); err != nil {
		return domain.Report{}, fmt.Errorf("complete session: %w", err)
	}

	// Best-effort push of session evidence to CV-service; failure leaves evidence_pending=true.
	if pushCtx, ok := s.evidenceContext(ctx); ok {
		s.pushEvidence(pushCtx, sess, report)
	} else {
		s.log.DebugContext(ctx, "no service credentials for evidence push; left pending for worker",
			"session_id", sess.ID)
	}
	return report.Project(domain.ReportViewUser), nil
}

// evidenceContext returns a ctx that authenticates to CV-service as this
// service (role SERVICE), never as the end user. ok=false means no usable
// credentials: the session stays evidence_pending for the worker.
func (s *Service) evidenceContext(ctx context.Context) (context.Context, bool) {
	if s.serviceTokens != nil {
		tok, err := s.serviceTokens.ServiceToken(ctx)
		if err != nil {
			s.log.WarnContext(ctx, "issue service token for evidence push failed", "error", err)
			return ctx, false
		}
		return WithPrincipal(ctx, Principal{
			UserID:   "interview-service",
			Roles:    []domain.Role{domain.RoleService},
			RawToken: tok,
		}), true
	}
	if s.opt.AllowUnauthenticatedEvidenceRetry {
		// Dev CV_FAKE: no credentials at all; never leak the user's JWT downstream.
		return WithPrincipal(ctx, Principal{}), true
	}
	return ctx, false
}

// evidenceLease is how long a claimed/just-completed session is reserved for one pusher.
func (s *Service) evidenceLease() time.Duration { return 2 * s.opt.CVTimeout }

// markCtx detaches repo bookkeeping from caller cancellation so a shutdown or
// client disconnect cannot lose the outcome of a push that already happened.
func markCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

// pushEvidence pushes the report evidence using ctx as-is (callers pass a
// service ctx from evidenceContext). On UNAUTHENTICATED it drops the cached
// service token and retries once with a fresh one. On failure it records the
// retry schedule, unless the caller's ctx was canceled.
func (s *Service) pushEvidence(ctx context.Context, sess domain.Session, report domain.Report) bool {
	req := CVPushEvidenceReq{
		SessionID: sess.ID,
		CVID:      sess.CVID,
		JDID:      sess.JDID,
		Evidences: report.CollectEvidences(),
	}
	err := s.pushOnce(ctx, req)
	if errors.Is(err, domain.ErrUnauthenticated) && s.serviceTokens != nil && ctx.Err() == nil {
		s.log.WarnContext(ctx, "CV rejected service token; refreshing and retrying once", "session_id", sess.ID)
		s.serviceTokens.Invalidate()
		if fresh, ok := s.evidenceContext(ctx); ok {
			err = s.pushOnce(fresh, req)
		}
	}
	if err != nil {
		s.recordEvidenceFailure(ctx, sess, err)
		return false
	}
	mctx, cancel := markCtx(ctx)
	defer cancel()
	if err := s.repo.MarkEvidenceSynced(mctx, sess.ID); err != nil {
		s.log.WarnContext(ctx, "mark evidence synced failed", "session_id", sess.ID, "error", err)
		return false
	}
	return true
}

func (s *Service) pushOnce(ctx context.Context, req CVPushEvidenceReq) error {
	cvCtx, cancelCV := context.WithTimeout(ctx, s.opt.CVTimeout)
	defer cancelCV()
	_, err := s.cv.PushSessionEvidence(cvCtx, req)
	return err
}

func (s *Service) recordEvidenceFailure(ctx context.Context, sess domain.Session, pushErr error) {
	if ctx.Err() != nil || errors.Is(pushErr, context.Canceled) {
		// Shutdown/cancel is not a CV failure; the lease expiry makes it due again.
		s.log.InfoContext(ctx, "push session evidence interrupted; attempt not counted", "session_id", sess.ID)
		return
	}
	mctx, cancel := markCtx(ctx)
	defer cancel()
	attempts := sess.EvidenceAttempts + 1
	if domain.IsPermanentCV(pushErr) || attempts >= s.opt.EvidenceMaxAttempts {
		s.log.ErrorContext(ctx, "push session evidence abandoned",
			"session_id", sess.ID, "attempts", attempts, "permanent", domain.IsPermanentCV(pushErr), "error", pushErr)
		if err := s.repo.MarkEvidenceFailed(mctx, sess.ID, attempts); err != nil {
			s.log.WarnContext(ctx, "mark evidence failed failed", "session_id", sess.ID, "error", err)
		}
		return
	}
	next := s.clock.Now().UTC().Add(s.evidenceBackoff(attempts))
	s.log.WarnContext(ctx, "push session evidence failed; queued for retry",
		"session_id", sess.ID, "attempts", attempts, "next_at", next, "error", pushErr)
	if err := s.repo.MarkEvidenceRetry(mctx, sess.ID, attempts, next); err != nil {
		s.log.WarnContext(ctx, "mark evidence retry failed", "session_id", sess.ID, "error", err)
	}
}

// evidenceBackoff returns base*2^(attempt-1) capped at max, scaled by a jitter
// factor in [0.5, 1) (1 when no Rand is configured).
func (s *Service) evidenceBackoff(attempt int) time.Duration {
	d := s.opt.EvidenceBackoffBase
	for i := 1; i < attempt && d < s.opt.EvidenceBackoffMax; i++ {
		d *= 2
	}
	if d > s.opt.EvidenceBackoffMax {
		d = s.opt.EvidenceBackoffMax
	}
	factor := 1.0
	if s.rand != nil {
		factor = 0.5 + 0.5*s.rand.Float64()
	}
	return time.Duration(float64(d) * factor)
}

// RetryPendingEvidence claims due sessions (pending, not failed, backoff/lease
// elapsed) and pushes them, authenticating to CV-service with a service token.
func (s *Service) RetryPendingEvidence(ctx context.Context) int {
	if s.serviceTokens == nil && !s.opt.AllowUnauthenticatedEvidenceRetry {
		if s.noProviderLogged.CompareAndSwap(false, true) {
			s.log.ErrorContext(ctx, "service token provider not configured (SERVICE_CLIENT_SECRET); evidence pushes stay pending until it is set")
		} else {
			s.log.DebugContext(ctx, "service token provider not configured; skipping evidence retry")
		}
		return 0
	}
	sessions, err := s.repo.ClaimPendingEvidenceSessions(ctx, s.clock.Now().UTC(), s.evidenceLease(), s.opt.EvidenceBatchSize)
	if err != nil {
		s.log.WarnContext(ctx, "claim pending evidence sessions failed", "error", err)
		return 0
	}
	if len(sessions) == 0 {
		return 0
	}
	callCtx, ok := s.evidenceContext(ctx)
	if !ok {
		return 0
	}

	synced := 0
	for _, sess := range sessions {
		if ctx.Err() != nil {
			break
		}
		report, err := s.repo.GetReport(ctx, sess.ID)
		if err != nil {
			s.log.WarnContext(ctx, "load report for evidence retry failed", "session_id", sess.ID, "error", err)
			s.recordEvidenceFailure(ctx, sess, err)
			continue
		}
		if s.pushEvidence(callCtx, sess, report) {
			synced++
		}
	}
	return synced
}

// RunEvidenceWorker periodically retries pending CV evidence pushes until ctx is canceled.
func (s *Service) RunEvidenceWorker(ctx context.Context) {
	ticker := time.NewTicker(s.opt.EvidenceRetryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.RetryPendingEvidence(ctx)
		}
	}
}
