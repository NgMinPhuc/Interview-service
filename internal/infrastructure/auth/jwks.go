// Package auth implements RS256 JWT verification via Identity GetJwks and
// internal service token acquisition via Identity IssueServiceToken.
package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	identitypb "github.com/NgMinPhuc/Interview-service/gen/proto/identity"
	"github.com/NgMinPhuc/Interview-service/internal/application"
	"github.com/NgMinPhuc/Interview-service/internal/domain"
)

// JWKSFetcher fetches the active RSA public keys from Identity-service.
type JWKSFetcher interface {
	GetJwks(ctx context.Context) ([]*identitypb.Jwk, error)
}

type grpcJWKSFetcher struct {
	client  identitypb.IdentityServiceClient
	timeout time.Duration
}

// NewGRPCJWKSFetcher wraps an IdentityServiceClient for GetJwks calls.
func NewGRPCJWKSFetcher(client identitypb.IdentityServiceClient, timeout time.Duration) JWKSFetcher {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return &grpcJWKSFetcher{client: client, timeout: timeout}
}

func (f *grpcJWKSFetcher) GetJwks(ctx context.Context) ([]*identitypb.Jwk, error) {
	callCtx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	resp, err := f.client.GetJwks(callCtx, &identitypb.GetJwksRequest{})
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) && (status.Code(err) == codes.Canceled || errors.Is(err, context.Canceled)) {
			return nil, fmt.Errorf("identity GetJwks: %v: %w", err, context.Canceled)
		}
		return nil, fmt.Errorf("identity GetJwks: %w", domain.ErrAuthUnavailable)
	}
	return resp.GetKeys(), nil
}

// JWKSVerifierOptions configures caching and claim checks on JWKSVerifier.
type JWKSVerifierOptions struct {
	CacheTTL           time.Duration
	MinRefreshInterval time.Duration
	ExpectedIssuer     string
	ExpectedAudience   string
	Clock              func() time.Time
}

// JWKSVerifier verifies RS256 JWTs locally using cached public keys fetched from
// Identity GetJwks, automatically refreshing when an unknown kid is seen.
type JWKSVerifier struct {
	fetcher JWKSFetcher
	opt     JWKSVerifierOptions

	mu          sync.RWMutex
	keys        map[string]*rsa.PublicKey
	defaultKey  *rsa.PublicKey
	lastFetched time.Time
}

// NewJWKSVerifier constructs a JWKSVerifier.
func NewJWKSVerifier(fetcher JWKSFetcher, opt JWKSVerifierOptions) *JWKSVerifier {
	if opt.CacheTTL <= 0 {
		opt.CacheTTL = 5 * time.Minute
	}
	if opt.MinRefreshInterval <= 0 {
		opt.MinRefreshInterval = 5 * time.Second
	}
	if opt.Clock == nil {
		opt.Clock = func() time.Time { return time.Now().UTC() }
	}
	return &JWKSVerifier{
		fetcher: fetcher,
		opt:     opt,
		keys:    map[string]*rsa.PublicKey{},
	}
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

type jwtClaims struct {
	Sub     string          `json:"sub"`
	UserID  string          `json:"userId"`
	UserID2 string          `json:"user_id"`
	Role    string          `json:"role"`
	Roles   []string        `json:"roles"`
	Iss     string          `json:"iss"`
	Aud     json.RawMessage `json:"aud"`
	Exp     *float64        `json:"exp"`
	Nbf     *float64        `json:"nbf"`
}

// Verify parses, validates signature and claims, and extracts Principal.
func (v *JWKSVerifier) Verify(ctx context.Context, token string) (application.Principal, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return application.Principal{}, fmt.Errorf("malformed jwt: %w", domain.ErrUnauthenticated)
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return application.Principal{}, fmt.Errorf("decode jwt header: %w", domain.ErrUnauthenticated)
	}
	var hdr jwtHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return application.Principal{}, fmt.Errorf("parse jwt header: %w", domain.ErrUnauthenticated)
	}
	if hdr.Alg != "RS256" {
		return application.Principal{}, fmt.Errorf("unsupported jwt alg %q: %w", hdr.Alg, domain.ErrUnauthenticated)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return application.Principal{}, fmt.Errorf("decode jwt payload: %w", domain.ErrUnauthenticated)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return application.Principal{}, fmt.Errorf("decode jwt signature: %w", domain.ErrUnauthenticated)
	}

	pubKey, err := v.resolveKey(ctx, hdr.Kid)
	if err != nil {
		return application.Principal{}, err
	}

	signingInput := parts[0] + "." + parts[1]
	digest := sha256.Sum256([]byte(signingInput))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return application.Principal{}, fmt.Errorf("invalid jwt signature: %w", domain.ErrUnauthenticated)
	}

	var claims jwtClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return application.Principal{}, fmt.Errorf("parse jwt claims: %w", domain.ErrUnauthenticated)
	}

	now := v.opt.Clock()
	if claims.Exp == nil {
		return application.Principal{}, fmt.Errorf("jwt missing exp: %w", domain.ErrUnauthenticated)
	}
	if now.Unix() >= int64(*claims.Exp) {
		return application.Principal{}, fmt.Errorf("jwt expired: %w", domain.ErrUnauthenticated)
	}
	if claims.Nbf != nil && now.Unix() < int64(*claims.Nbf) {
		return application.Principal{}, fmt.Errorf("jwt not yet valid: %w", domain.ErrUnauthenticated)
	}
	if v.opt.ExpectedIssuer != "" && claims.Iss != v.opt.ExpectedIssuer {
		return application.Principal{}, fmt.Errorf("jwt issuer mismatch: %w", domain.ErrUnauthenticated)
	}
	if v.opt.ExpectedAudience != "" && !matchesAudience(claims.Aud, v.opt.ExpectedAudience) {
		return application.Principal{}, fmt.Errorf("jwt audience mismatch: %w", domain.ErrUnauthenticated)
	}

	userID := claims.UserID
	if userID == "" {
		userID = claims.UserID2
	}
	if userID == "" {
		userID = claims.Sub
	}
	if userID == "" {
		return application.Principal{}, fmt.Errorf("jwt missing subject: %w", domain.ErrUnauthenticated)
	}

	roles := extractRoles(claims.Role, claims.Roles)
	return application.Principal{
		UserID: userID,
		Roles:  roles,
	}, nil
}

func (v *JWKSVerifier) resolveKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	now := v.opt.Clock()
	v.mu.RLock()
	expired := v.lastFetched.IsZero() || now.Sub(v.lastFetched) > v.opt.CacheTTL
	var key *rsa.PublicKey
	if !expired {
		if kid != "" {
			key = v.keys[kid]
		} else {
			key = v.defaultKey
		}
	}
	canRefresh := v.lastFetched.IsZero() || now.Sub(v.lastFetched) >= v.opt.MinRefreshInterval
	v.mu.RUnlock()

	if key != nil {
		return key, nil
	}
	if !expired && !canRefresh {
		return nil, fmt.Errorf("unknown jwt kid %q: %w", kid, domain.ErrUnauthenticated)
	}

	if err := v.refresh(ctx); err != nil {
		return nil, err
	}

	v.mu.RLock()
	defer v.mu.RUnlock()
	if kid != "" {
		key = v.keys[kid]
	} else {
		key = v.defaultKey
	}
	if key == nil {
		return nil, fmt.Errorf("unknown jwt kid %q: %w", kid, domain.ErrUnauthenticated)
	}
	return key, nil
}

func (v *JWKSVerifier) refresh(ctx context.Context) error {
	jwks, err := v.fetcher.GetJwks(ctx)
	if err != nil {
		return err
	}
	parsed := make(map[string]*rsa.PublicKey, len(jwks))
	var first *rsa.PublicKey
	for _, j := range jwks {
		if !strings.EqualFold(j.GetKty(), "RSA") {
			continue
		}
		pub, err := parseRSAPublicKey(j.GetN(), j.GetE())
		if err != nil {
			continue
		}
		if j.GetKid() != "" {
			parsed[j.GetKid()] = pub
		}
		if first == nil {
			first = pub
		}
	}
	v.mu.Lock()
	v.keys = parsed
	v.defaultKey = first
	v.lastFetched = v.opt.Clock()
	v.mu.Unlock()
	return nil
}

func parseRSAPublicKey(nStr, eStr string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(nStr)
	if err != nil || len(nBytes) == 0 {
		return nil, fmt.Errorf("invalid jwk modulus")
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(eStr)
	if err != nil || len(eBytes) == 0 {
		return nil, fmt.Errorf("invalid jwk exponent")
	}
	e := 0
	for _, b := range eBytes {
		e = e<<8 | int(b)
	}
	if e <= 1 {
		return nil, fmt.Errorf("invalid jwk exponent value")
	}
	return &rsa.PublicKey{
		N: new(big.Int).SetBytes(nBytes),
		E: e,
	}, nil
}

func matchesAudience(raw json.RawMessage, expected string) bool {
	if len(raw) == 0 {
		return false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return single == expected
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		for _, a := range many {
			if a == expected {
				return true
			}
		}
	}
	return false
}

func extractRoles(single string, many []string) []domain.Role {
	raw := make([]string, 0, len(many)+1)
	if single != "" {
		raw = append(raw, single)
	}
	raw = append(raw, many...)
	seen := map[domain.Role]struct{}{}
	out := make([]domain.Role, 0, len(raw))
	for _, r := range raw {
		norm := normalizeRole(r)
		if norm == domain.RoleUnspecified {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	if len(out) == 0 {
		out = []domain.Role{domain.RoleCandidate}
	}
	return out
}

func normalizeRole(r string) domain.Role {
	r = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(r)), "ROLE_")
	switch r {
	case "CANDIDATE":
		return domain.RoleCandidate
	case "ADMIN":
		return domain.RoleAdmin
	case "SERVICE":
		return domain.RoleService
	default:
		return domain.RoleUnspecified
	}
}
