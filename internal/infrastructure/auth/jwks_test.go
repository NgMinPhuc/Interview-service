package auth_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	identitypb "github.com/NgMinPhuc/Interview-service/gen/proto/identity"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
	"github.com/NgMinPhuc/Interview-service/internal/infrastructure/auth"
)

type stubJWKSFetcher struct {
	calls atomic.Int32
	keys  []*identitypb.Jwk
}

func (s *stubJWKSFetcher) GetJwks(_ context.Context) ([]*identitypb.Jwk, error) {
	s.calls.Add(1)
	return s.keys, nil
}

func generateKey(t *testing.T, kid string) (*rsa.PrivateKey, *identitypb.Jwk) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	pub := &priv.PublicKey
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	jwk := &identitypb.Jwk{
		Kty: "RSA",
		Kid: kid,
		Use: "sig",
		Alg: "RS256",
		N:   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(eBytes),
	}
	return priv, jwk
}

func signJWT(t *testing.T, priv *rsa.PrivateKey, header, claims map[string]any) string {
	t.Helper()
	hJSON, _ := json.Marshal(header)
	cJSON, _ := json.Marshal(claims)
	h64 := base64.RawURLEncoding.EncodeToString(hJSON)
	c64 := base64.RawURLEncoding.EncodeToString(cJSON)
	input := h64 + "." + c64
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestJWKSVerifierValidExpiredInvalidAndKidRotation(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	priv1, jwk1 := generateKey(t, "kid-1")
	priv2, jwk2 := generateKey(t, "kid-2")

	fetcher := &stubJWKSFetcher{keys: []*identitypb.Jwk{jwk1}}
	verifier := auth.NewJWKSVerifier(fetcher, auth.JWKSVerifierOptions{
		CacheTTL:           5 * time.Minute,
		MinRefreshInterval: time.Millisecond,
		ExpectedIssuer:     "identity-service",
		ExpectedAudience:   "interview-platform",
		Clock:              func() time.Time { return now },
	})

	// 1. Valid candidate token.
	tok1 := signJWT(t, priv1, map[string]any{"alg": "RS256", "kid": "kid-1"}, map[string]any{
		"sub":    "auth-1",
		"userId": "user-1",
		"roles":  []string{"CANDIDATE"},
		"iss":    "identity-service",
		"aud":    []string{"interview-platform"},
		"exp":    now.Add(10 * time.Minute).Unix(),
	})
	p, err := verifier.Verify(context.Background(), tok1)
	if err != nil {
		t.Fatalf("Verify valid token failed: %v", err)
	}
	if p.UserID != "user-1" || !p.HasRole(domain.RoleCandidate) {
		t.Fatalf("unexpected principal: %+v", p)
	}
	// Second verify hits cache (no second GetJwks call).
	if _, err := verifier.Verify(context.Background(), tok1); err != nil {
		t.Fatalf("cached Verify failed: %v", err)
	}
	if got := fetcher.calls.Load(); got != 1 {
		t.Fatalf("expected 1 GetJwks call (cached), got %d", got)
	}

	// 2. Expired token -> ErrUnauthenticated.
	expired := signJWT(t, priv1, map[string]any{"alg": "RS256", "kid": "kid-1"}, map[string]any{
		"sub": "user-1",
		"iss": "identity-service",
		"aud": "interview-platform",
		"exp": now.Add(-1 * time.Minute).Unix(),
	})
	if _, err := verifier.Verify(context.Background(), expired); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated for expired token, got %v", err)
	}

	// 3. Tampered signature -> ErrUnauthenticated.
	if _, err := verifier.Verify(context.Background(), tok1+"tampered"); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated for tampered token, got %v", err)
	}

	// 4. Key rotation: unknown kid-2 triggers auto-refresh after MinRefreshInterval.
	fetcher.keys = []*identitypb.Jwk{jwk1, jwk2}
	now = now.Add(2 * time.Second)
	tok2 := signJWT(t, priv2, map[string]any{"alg": "RS256", "kid": "kid-2"}, map[string]any{
		"sub":   "identity-service",
		"roles": []string{"SERVICE"},
		"iss":   "identity-service",
		"aud":   "interview-platform",
		"exp":   now.Add(5 * time.Minute).Unix(),
	})
	p2, err := verifier.Verify(context.Background(), tok2)
	if err != nil {
		t.Fatalf("Verify rotated kid-2 failed: %v", err)
	}
	if p2.UserID != "identity-service" || !p2.HasRole(domain.RoleService) {
		t.Fatalf("unexpected service principal: %+v", p2)
	}
	if got := fetcher.calls.Load(); got != 2 {
		t.Fatalf("expected 2 GetJwks calls after rotation, got %d", got)
	}
}

type stubIdentityClient struct {
	identitypb.IdentityServiceClient
	calls atomic.Int32
}

func (s *stubIdentityClient) IssueServiceToken(_ context.Context, _ *identitypb.IssueServiceTokenRequest, _ ...grpc.CallOption) (*identitypb.IssueServiceTokenResponse, error) {
	s.calls.Add(1)
	return &identitypb.IssueServiceTokenResponse{
		AccessToken: "svc-jwt-token",
		ExpiresAt:   timestamppb.New(time.Now().Add(5 * time.Minute)),
		TokenType:   "Bearer",
	}, nil
}

func TestServiceTokenClientCachesToken(t *testing.T) {
	stub := &stubIdentityClient{}
	cli := auth.NewServiceTokenClient(stub, "interview-service", "secret", nil, time.Second)
	t1, err := cli.ServiceToken(context.Background())
	if err != nil || t1 != "svc-jwt-token" {
		t.Fatalf("ServiceToken #1 failed: %q %v", t1, err)
	}
	t2, err := cli.ServiceToken(context.Background())
	if err != nil || t2 != "svc-jwt-token" {
		t.Fatalf("ServiceToken #2 failed: %q %v", t2, err)
	}
	if stub.calls.Load() != 1 {
		t.Fatalf("expected 1 IssueServiceToken call (cached), got %d", stub.calls.Load())
	}
}
