package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/gin-gonic/gin"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/admin"
	"github.com/damchi/sport-challenge-api/internal/api"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/exercise"
	"github.com/damchi/sport-challenge-api/internal/health"
	"github.com/damchi/sport-challenge-api/internal/invitation"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/config"
	"github.com/damchi/sport-challenge-api/internal/platform/httpx"
	"github.com/damchi/sport-challenge-api/internal/sport"
	"github.com/damchi/sport-challenge-api/internal/user"
	"github.com/damchi/sport-challenge-api/internal/wod"
)

// server gathers the handlers of every operation of the contract.
type server struct {
	health.Handler
	userHandler
	sportHandler
	exerciseHandler
	challengeHandler
	activityHandler
	leaderboardHandler
	invitationHandler
	wodHandler
	adminHandler
}

// These aliases name the embedded handlers: embedding the *Handler of each
// module directly would clash with health.Handler, as every field would be
// called Handler.
type (
	userHandler      = *user.Handler
	sportHandler     = *sport.Handler
	exerciseHandler  = *exercise.Handler
	challengeHandler = *challenge.Handler
	activityHandler  = *activity.Handler

	leaderboardHandler = *leaderboard.Handler
	invitationHandler  = *invitation.Handler
	wodHandler         = *wod.Handler
	adminHandler       = *admin.Handler
)

// checkTrustedProxies refuses to start a deployed API without trusted
// proxies: behind Cloud Run every request comes from the proxy, so all the
// clients would share the bucket of its address and one of them could have
// everyone refused. Only the API needs them, hence a check here rather than
// in the configuration the worker shares.
func checkTrustedProxies(env config.Environment, proxies []string) error {
	if env != config.EnvLocal && len(proxies) == 0 {
		return errors.New("invalid configuration: TRUSTED_PROXIES is required outside the local environment")
	}
	return nil
}

// routerOptions are the settings of the middlewares of newRouter.
type routerOptions struct {
	allowedOrigins []string
	// trustedProxies are the only peers whose X-Forwarded-For is read.
	trustedProxies []string
	// ipLimiter bounds the requests of an IP address, userLimiter the write
	// requests of a user.
	ipLimiter   *httpx.RateLimiter
	userLimiter *httpx.RateLimiter
}

// resolveUser is the resolver of CurrentUser: the local user of the token,
// created on first login, refused when deleted, or blocked outside the
// routes the policy of the users leaves open to it.
func resolveUser(users *user.Service) auth.UserIDResolver {
	return func(ctx context.Context, claims auth.Claims, route string) (string, error) {
		u, err := users.GetOrCreateBySubject(ctx, claims.Subject, claims.Email, route)
		return u.ID, err
	}
}

// newRouter registers the routes of the contract behind the middlewares of
// README §5.7: Timeout, CORS, RateLimitIP, then the protection (Authenticate,
// CurrentUser, RateLimitUser) on every route except the public list below.
// Protect is added before the routes, so it applies to all of them, including
// the ones added later. Each request is then checked against the contract
// before its handler runs; an invalid request to an /admin route without the
// admin permission answers 404 not_found, as a valid one does
// (admin.HideInvalidRequest).
func newRouter(logger *slog.Logger, opts routerOptions, handler api.StrictServerInterface, verifier auth.TokenVerifier, resolve auth.UserIDResolver) (*gin.Engine, error) {
	spec, err := api.GetSpec()
	if err != nil {
		return nil, fmt.Errorf("load embedded contract: %w", err)
	}
	validate, err := httpx.RequestValidator(spec, logger, admin.HideInvalidRequest)
	if err != nil {
		return nil, err
	}

	// The only routes served without an access token. Keep it in line with
	// the "security: []" of api/openapi.yaml.
	public := []string{
		"GET /health",
		"GET /ready",
	}
	router := httpx.NewRouter(logger)
	router.Use(httpx.Timeout(requestTimeout))
	if err := router.SetTrustedProxies(opts.trustedProxies); err != nil {
		return nil, fmt.Errorf("trusted proxies: %w", err)
	}
	// CORS goes before Protect: it answers the preflights, which Protect lets
	// through without a token.
	router.Use(httpx.CORS(opts.allowedOrigins))
	// Before Protect: a flood is refused before any token is verified.
	router.Use(httpx.RateLimitIP(opts.ipLimiter, logger))
	router.Use(auth.Protect(public,
		auth.Authenticate(verifier, logger),
		auth.CurrentUser(resolve, logger),
		httpx.RateLimitUser(opts.userLimiter, auth.UserID, logger),
	))
	// The generated defaults send err.Error() to the client: every error
	// handler is replaced by one that answers in the API error format.
	strict := api.NewStrictHandlerWithOptions(handler, nil, api.StrictGinServerOptions{
		RequestErrorHandlerFunc:  httpx.BadRequestHandler(logger, admin.HideInvalidRequest),
		HandlerErrorFunc:         httpx.ErrorHandler(logger),
		ResponseErrorHandlerFunc: httpx.ErrorHandler(logger),
	})
	api.RegisterHandlersWithOptions(router, strict, api.GinServerOptions{
		ErrorHandler: httpx.InvalidParamHandler(logger, admin.HideInvalidRequest),
		Middlewares:  []api.MiddlewareFunc{api.MiddlewareFunc(validate)},
	})
	return router, nil
}

// logRoutes lists the registered routes at debug level, as Gin's debug mode
// would, without leaving the JSON log format.
func logRoutes(logger *slog.Logger, routes gin.RoutesInfo) {
	list := make([]string, 0, len(routes))
	for _, r := range routes {
		list = append(list, r.Method+" "+r.Path)
	}
	logger.Debug("routes registered", slog.Any("routes", list))
}
