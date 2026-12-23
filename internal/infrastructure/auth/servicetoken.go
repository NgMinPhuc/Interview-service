package auth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	identitypb "github.com/NgMinPhuc/Interview-service/gen/proto/identity"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// ServiceTokenClient acquires and caches a service JWT via Identity IssueServiceToken.
type ServiceTokenClient struct {
	client       identitypb.IdentityServiceClient
	clientID     string
	clientSecret string
	scopes       []string
	timeout      time.Duration
	clock        func() time.Time

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

// NewServiceTokenClient constructs a ServiceTokenClient.
func NewServiceTokenClient(client identitypb.IdentityServiceClient, clientID, clientSecret string, scopes []string, timeout time.Duration) *ServiceTokenClient {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return &ServiceTokenClient{
		client:       client,
		clientID:     clientID,
		clientSecret: clientSecret,
		scopes:       scopes,
		timeout:      timeout,
		clock:        func() time.Time { return time.Now().UTC() },
	}
}

// Invalidate drops the cached token (e.g. after the callee rejected it).
func (c *ServiceTokenClient) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = ""
	c.expiresAt = time.Time{}
}

// ServiceToken returns a cached service JWT or requests a fresh one from Identity.
func (c *ServiceTokenClient) ServiceToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.clock()
	if c.token != "" && now.Add(30*time.Second).Before(c.expiresAt) {
		return c.token, nil
	}

	callCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	resp, err := c.client.IssueServiceToken(callCtx, &identitypb.IssueServiceTokenRequest{
		ClientId:     c.clientID,
		ClientSecret: c.clientSecret,
		Scopes:       c.scopes,
	})
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) && (status.Code(err) == codes.Canceled || errors.Is(err, context.Canceled)) {
			return "", fmt.Errorf("identity IssueServiceToken: %v: %w", err, context.Canceled)
		}
		return "", fmt.Errorf("identity IssueServiceToken: %w", domain.ErrAuthUnavailable)
	}
	if resp.GetAccessToken() == "" {
		return "", fmt.Errorf("identity IssueServiceToken: empty token: %w", domain.ErrAuthUnavailable)
	}
	exp := now.Add(4 * time.Minute)
	if resp.GetExpiresAt() != nil {
		exp = resp.GetExpiresAt().AsTime().UTC()
	}
	c.token = resp.GetAccessToken()
	c.expiresAt = exp
	return c.token, nil
}
