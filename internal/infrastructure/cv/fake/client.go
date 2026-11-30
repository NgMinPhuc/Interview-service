// Package fake provides a deterministic in-process CVClient stand-in for local
// development (CV_FAKE=1) and tests.
package fake

import (
	"context"
	"sync"

	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// Client is a deterministic fake CVClient.
type Client struct {
	mu      sync.Mutex
	PushErr error
	// PushErrBySession overrides PushErr for specific session ids.
	PushErrBySession map[string]error
	PushCalls        int // every PushSessionEvidence call, successful or not
	Pushed           []application.CVPushEvidenceReq
	PushedTokens     []string
}

// GetProfile returns a deterministic mid-level candidate profile.
func (c *Client) GetProfile(_ context.Context, cvID, jdID string) (domain.CandidateProfile, error) {
	return domain.CandidateProfile{
		CVID:        cvID,
		JDID:        jdID,
		TargetLevel: domain.SkillLevelMid,
		CVSkillIDs:  []string{"go-concurrency", "postgresql-indexing"},
		JDSkills: []domain.JdSkill{
			{SkillID: "go-concurrency", RequiredLevel: domain.SkillLevelMid, Weight: 0.4},
			{SkillID: "postgresql-indexing", RequiredLevel: domain.SkillLevelMid, Weight: 0.35},
			{SkillID: "distributed-systems", RequiredLevel: domain.SkillLevelMid, Weight: 0.25},
		},
		GapSkillIDs: []string{"distributed-systems"},
		CVPassages: []domain.CvPassage{
			{
				PassageID: "passage-1",
				Type:      domain.CvPassageTypeProject,
				Text:      "Built a high-throughput Go microservice backed by PostgreSQL.",
			},
		},
	}, nil
}

// PushSessionEvidence records the pushed evidence or returns PushErr if configured.
func (c *Client) PushSessionEvidence(ctx context.Context, req application.CVPushEvidenceReq) (uint32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.PushCalls++
	if err, ok := c.PushErrBySession[req.SessionID]; ok && err != nil {
		return 0, err
	}
	if c.PushErr != nil {
		return 0, c.PushErr
	}
	c.Pushed = append(c.Pushed, req)
	c.PushedTokens = append(c.PushedTokens, application.RawTokenFrom(ctx))
	return uint32(len(req.Evidences)), nil
}

// Calls returns how many PushSessionEvidence calls were made (including failures).
func (c *Client) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.PushCalls
}

// PushedCount returns how many PushSessionEvidence calls succeeded.
func (c *Client) PushedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.Pushed)
}
