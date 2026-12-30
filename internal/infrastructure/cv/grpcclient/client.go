// Package grpcclient implements application.CVClient over gRPC to CV-service.
package grpcclient

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/NgMinPhuc/Interview-service/gen/proto/common"
	cvpb "github.com/NgMinPhuc/Interview-service/gen/proto/cv"
	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// Client talks to cv.CvService over gRPC.
type Client struct {
	stub cvpb.CvServiceClient
}

// New constructs a CV gRPC client on conn.
func New(conn grpc.ClientConnInterface) *Client {
	return &Client{stub: cvpb.NewCvServiceClient(conn)}
}

// GetProfile calls cv.CvService/GetProfile.
func (c *Client) GetProfile(ctx context.Context, cvID, jdID string) (domain.CandidateProfile, error) {
	resp, err := c.stub.GetProfile(ctx, &cvpb.GetProfileRequest{
		CvId: cvID,
		JdId: jdID,
	})
	if err != nil {
		return domain.CandidateProfile{}, mapCVError(ctx, "GetProfile", err)
	}
	p := resp.GetProfile()
	if p == nil {
		return domain.CandidateProfile{}, fmt.Errorf("cv GetProfile: empty profile: %w", domain.ErrCVNotFound)
	}
	jdSkills := make([]domain.JdSkill, 0, len(p.GetJdSkills()))
	for _, js := range p.GetJdSkills() {
		jdSkills = append(jdSkills, domain.JdSkill{
			SkillID:       js.GetSkillId(),
			RequiredLevel: domain.SkillLevel(js.GetRequiredLevel()),
			Weight:        js.GetWeight(),
		})
	}
	passages := make([]domain.CvPassage, 0, len(p.GetCvPassages()))
	for _, cp := range p.GetCvPassages() {
		passages = append(passages, domain.CvPassage{
			PassageID: cp.GetPassageId(),
			Type:      domain.CvPassageType(cp.GetType()),
			Text:      cp.GetText(),
			Embedding: cp.GetEmbedding(),
		})
	}
	return domain.CandidateProfile{
		CVID:        p.GetCvId(),
		JDID:        p.GetJdId(),
		TargetLevel: domain.SkillLevel(p.GetTargetLevel()),
		CVSkillIDs:  p.GetCvSkillIds(),
		JDSkills:    jdSkills,
		GapSkillIDs: p.GetGapSkillIds(),
		CVPassages:  passages,
		JDTitle:     p.GetJdTitle(),
		JDText:      p.GetJdText(),
	}, nil
}

// PushSessionEvidence calls cv.CvService/PushSessionEvidence.
func (c *Client) PushSessionEvidence(ctx context.Context, req application.CVPushEvidenceReq) (uint32, error) {
	evidences := make([]*commonpb.NuggetEvidence, 0, len(req.Evidences))
	for _, e := range req.Evidences {
		evidences = append(evidences, &commonpb.NuggetEvidence{
			SkillId:    e.SkillID,
			NuggetId:   e.NuggetID,
			NuggetText: e.NuggetText,
			Importance: commonpb.NuggetImportance(e.Importance),
			Label:      commonpb.NuggetLabel(e.Label),
			Quote:      e.Quote,
			CardId:     e.CardID,
			ChunkIds:   e.ChunkIDs,
		})
	}
	resp, err := c.stub.PushSessionEvidence(ctx, &cvpb.PushSessionEvidenceRequest{
		SessionId: req.SessionID,
		CvId:      req.CVID,
		JdId:      req.JDID,
		Evidences: evidences,
	})
	if err != nil {
		return 0, mapCVPushError(ctx, err)
	}
	return resp.GetStoredCount(), nil
}

func mapCVError(ctx context.Context, rpc string, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) && (status.Code(err) == codes.Canceled || errors.Is(err, context.Canceled)) {
		return fmt.Errorf("cv %s: %v: %w", rpc, err, context.Canceled)
	}
	switch status.Code(err) {
	case codes.NotFound:
		return fmt.Errorf("cv %s: %v: %w", rpc, err, domain.ErrCVNotFound)
	case codes.InvalidArgument:
		return fmt.Errorf("cv %s: %v: %w", rpc, err, domain.ErrInvalidArgument)
	case codes.PermissionDenied:
		return fmt.Errorf("cv %s: %v: %w", rpc, err, domain.ErrPermissionDenied)
	case codes.Unauthenticated:
		return fmt.Errorf("cv %s: %v: %w", rpc, err, domain.ErrUnauthenticated)
	default:
		return fmt.Errorf("cv %s: %v: %w", rpc, err, domain.ErrCVUnavailable)
	}
}

// mapCVPushError maps PushSessionEvidence failures. Codes that retrying cannot
// fix (NOT_FOUND, INVALID_ARGUMENT) also wrap domain.ErrCVRejected so callers
// stop retrying. UNAUTHENTICATED and PERMISSION_DENIED stay transient: they can
// come from a stale token or a temporary Identity/CV misconfiguration.
func mapCVPushError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) && (status.Code(err) == codes.Canceled || errors.Is(err, context.Canceled)) {
		return fmt.Errorf("cv PushSessionEvidence: %v: %w", err, context.Canceled)
	}
	switch status.Code(err) {
	case codes.NotFound, codes.InvalidArgument:
		return fmt.Errorf("%w: %w", domain.ErrCVRejected, mapCVError(ctx, "PushSessionEvidence", err))
	default:
		return mapCVError(ctx, "PushSessionEvidence", err)
	}
}
