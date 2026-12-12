package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/time/rate"
)

const (
	// leeway tolerates clock differences on exp and nbf.
	leeway = 60 * time.Second
	// jwksRefreshInterval refreshes the keys in the background.
	jwksRefreshInterval = time.Hour
	// unknownKeyRefreshEvery limits the refreshes triggered by a token signed
	// with an unknown key, so an attacker cannot make the API download the
	// JWKS in a loop.
	unknownKeyRefreshEvery = 5 * time.Minute
	// jwksHTTPTimeout bounds each JWKS download. jwkset also uses it as the
	// deadline of an unknown-key refresh, HTTP call included, so it must leave
	// time for that call. A token arriving while the limiter is exhausted still
	// fails at once: the limiter refuses a wait longer than the deadline.
	jwksHTTPTimeout = 5 * time.Second
	// machineGrantType marks Auth0 machine-to-machine (client credentials) tokens.
	machineGrantType = "client-credentials"
	machineSubSuffix = "@clients"
	// adminPermission is the Auth0 RBAC permission of the "admin" role
	// (docs/auth0-setup.md).
	adminPermission = "admin"
)

// Auth0Verifier verifies Auth0 access tokens: RS256 signature checked against
// the cached JWKS of the accepted domains, issuer (one of these domains),
// audience, exp and nbf. ID tokens fail the audience check (their audience is
// the client ID) and machine-to-machine tokens are rejected: only users call
// the API.
type Auth0Verifier struct {
	keys    keyfunc.Keyfunc
	parser  *jwt.Parser
	issuers []string
}

// NewAuth0Verifier returns a verifier for the API audience and the Auth0
// domains whose tokens are accepted (host names only): the token issuer
// domain, then, while the frontend moves to a new domain, the previous one.
// The keys of all the JWKS are pooled: a token may be signed by a key of
// another accepted domain, which is fine since they all belong to the same
// Auth0 tenant. ctx ends the background JWKS refresh. The JWKS are fetched in
// the background: an unreachable domain does not fail startup.
func NewAuth0Verifier(ctx context.Context, audience string, domains ...string) (*Auth0Verifier, error) {
	if len(domains) == 0 {
		return nil, errors.New("create verifier: no Auth0 domain")
	}
	return newVerifier(ctx, tenantOptions(audience, domains))
}

// tenantOptions builds the JWKS URL and the issuer Auth0 uses for each
// domain. An issuer ends with a slash: Auth0 puts it in every token's "iss".
func tenantOptions(audience string, domains []string) verifierOptions {
	opts := verifierOptions{audience: audience, unknownKeyRefreshEvery: unknownKeyRefreshEvery}
	for _, d := range domains {
		opts.jwksURLs = append(opts.jwksURLs, "https://"+d+"/.well-known/jwks.json")
		opts.issuers = append(opts.issuers, "https://"+d+"/")
	}
	return opts
}

type verifierOptions struct {
	jwksURLs               []string
	issuers                []string
	audience               string
	unknownKeyRefreshEvery time.Duration
}

func newVerifier(ctx context.Context, opts verifierOptions) (*Auth0Verifier, error) {
	keys, err := keyfunc.NewDefaultOverrideCtx(ctx, opts.jwksURLs, keyfunc.Override{
		Client:            jwksClient(),
		HTTPTimeout:       jwksHTTPTimeout,
		RateLimitWaitMax:  jwksHTTPTimeout,
		RefreshInterval:   jwksRefreshInterval,
		RefreshUnknownKID: rate.NewLimiter(rate.Every(opts.unknownKeyRefreshEvery), 1),
	})
	if err != nil {
		return nil, fmt.Errorf("create JWKS client: %w", err)
	}
	return &Auth0Verifier{
		keys:    keys,
		issuers: opts.issuers,
		// The parser takes a single issuer: Verify checks "iss" against all
		// the accepted ones.
		parser: jwt.NewParser(
			jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
			jwt.WithAudience(opts.audience),
			jwt.WithLeeway(leeway),
			jwt.WithExpirationRequired(),
			// exp and nbf are checked against the real time on purpose, never
			// against platform/clock: Auth0 issues them in real time, and an
			// offset clock (CLOCK_OFFSET, local only) would reject valid tokens.
		),
	}, nil
}

// jwksClient is dedicated to the JWKS download: bounded in time and never
// following a redirect away from the tenant.
func jwksClient() *http.Client {
	return &http.Client{
		Timeout: jwksHTTPTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

const (
	// emailClaim is the custom claim an Auth0 post-login Action adds with the
	// user's e-mail (docs/auth0-setup.md): an access token has no "email"
	// claim, and Auth0 only keeps custom claims with a namespace.
	emailClaim = "https://sport-challenge/email"
	// permissionsClaim holds the Auth0 RBAC permissions of the user on this
	// API ("Add Permissions in the Access Token").
	permissionsClaim = "permissions"
	// grantTypeClaim holds the grant type of the token, a string or an
	// array of strings (Auth0 gives both forms).
	grantTypeClaim = "gty"
)

// tokenClaims are the claims read from an Auth0 access token.
type tokenClaims struct {
	jwt.RegisteredClaims
	Scope string `json:"scope"`
	// GrantTypes, Email and Permissions are read by UnmarshalJSON on their
	// exact claim names.
	GrantTypes  []string `json:"-"`
	Email       string   `json:"-"`
	Permissions []string `json:"-"`
}

// UnmarshalJSON decodes the claims, reading the e-mail and the permissions
// on their exact names: encoding/json matches field names regardless of
// case, and only the claims Auth0 sets under these names may grant them.
// A permissions claim that is not an array of strings fails, hence an
// invalid token; so does a grant type claim (gty) that is neither a string
// nor an array of strings, Auth0 giving either.
func (c *tokenClaims) UnmarshalJSON(data []byte) error {
	type plain tokenClaims // no UnmarshalJSON: no recursion
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if v, ok := raw[grantTypeClaim]; ok {
		grantTypes, err := grantTypesOf(v)
		if err != nil {
			return fmt.Errorf("claim %s: %w", grantTypeClaim, err)
		}
		p.GrantTypes = grantTypes
	}
	if v, ok := raw[emailClaim]; ok {
		if err := json.Unmarshal(v, &p.Email); err != nil {
			return fmt.Errorf("claim %s: %w", emailClaim, err)
		}
	}
	if v, ok := raw[permissionsClaim]; ok {
		if err := json.Unmarshal(v, &p.Permissions); err != nil {
			return fmt.Errorf("claim %s: %w", permissionsClaim, err)
		}
	}
	*c = tokenClaims(p)
	return nil
}

// grantTypesOf reads a gty claim, a string or an array of strings.
func grantTypesOf(v json.RawMessage) ([]string, error) {
	var grantType string
	if err := json.Unmarshal(v, &grantType); err == nil {
		return []string{grantType}, nil
	}
	var grantTypes []string
	if err := json.Unmarshal(v, &grantTypes); err != nil {
		return nil, err
	}
	return grantTypes, nil
}

// Verify implements TokenVerifier.
func (v *Auth0Verifier) Verify(ctx context.Context, rawToken string) (Claims, error) {
	var c tokenClaims
	_, err := v.parser.ParseWithClaims(rawToken, &c, v.keys.KeyfuncCtx(ctx))
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		// The request ended or the JWKS did not answer in time: says nothing
		// about the token, so it is neither invalid nor expired.
		return Claims{}, fmt.Errorf("verify token: %w", err)
	case errors.Is(err, jwt.ErrTokenExpired):
		return Claims{}, fmt.Errorf("%w: %w", ErrTokenExpired, err)
	case err != nil:
		return Claims{}, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	case !slices.Contains(v.issuers, c.Issuer):
		return Claims{}, fmt.Errorf("%w: unexpected issuer", ErrInvalidToken)
	case c.Subject == "":
		return Claims{}, fmt.Errorf("%w: missing subject", ErrInvalidToken)
	case slices.Contains(c.GrantTypes, machineGrantType) || strings.HasSuffix(c.Subject, machineSubSuffix):
		return Claims{}, fmt.Errorf("%w: machine-to-machine token", ErrInvalidToken)
	}
	return Claims{
		Subject:   c.Subject,
		Email:     c.Email,
		ExpiresAt: c.ExpiresAt.Time,
		Scopes:    strings.Fields(c.Scope),
		Admin:     slices.Contains(c.Permissions, adminPermission),
	}, nil
}
