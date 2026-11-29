// Package web holds the HTTP application: dependencies, router and middleware.
package web

import (
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/magalz/agenda-clubber-lite/internal/auth"
	"github.com/magalz/agenda-clubber-lite/internal/config"
	"github.com/magalz/agenda-clubber-lite/internal/domain"
	webfs "github.com/magalz/agenda-clubber-lite/web"
)

// App carries the dependencies shared by the handlers.
type App struct {
	Cfg    config.Config
	Log    *slog.Logger
	Store  domain.Store
	Now    func() time.Time // UTC; tests set a fixed clock
	Assets *Assets
	Render *Renderer
	Limits Limits
}

// Limits are the rate limiters, one table for each action so that filling the
// keys of one (a limiter refuses new keys when its table is full) never refuses
// another. A client is an IPv4 address or an IPv6 /64 (see clientKey). They live
// in memory, so each process has its own count.
type Limits struct {
	Login             *auth.Limiter // 10 per minute per client: login
	Confirm           *auth.Limiter // 10 per minute per client: POST /confirmar and POST /confirmar-email
	Reset             *auth.Limiter // 10 per minute per client: the reset form
	Signup            *auth.Limiter // 5 per hour per client
	SignupEmail       *auth.Limiter // 5 per hour per email hash
	Resend            *auth.Limiter // 5 per hour per client: resend confirmation
	ResendEmail       *auth.Limiter // 5 per hour per email hash: resend confirmation
	Forgot            *auth.Limiter // 5 per hour per client: forgot password
	ForgotEmail       *auth.Limiter // 5 per hour per email hash: forgot password
	ProfileEmail      *auth.Limiter // 5 per hour per client: profile email change
	ProfileEmailEmail *auth.Limiter // 5 per hour per email hash: profile email change
	Suggestions       *auth.Limiter // 60 per minute per client
	PasswordCheck     *auth.Limiter // 30 per minute per user
	PasswordFailures  *auth.Limiter // 5 wrong passwords per 15 minutes per client: the login block
	Requests          *auth.Limiter // 10 per hour per user: join requests, new collectives and renames
	AnonymousMail     *auth.Limiter // 100 per 24 hours for the whole site: emails the flows without login trigger
}

// The budget of emails that the flows without login (sign-up, resend
// confirmation, forgot password) may trigger, counted for the whole site. The
// SMTP account is on a free plan of 1,000 emails a month, all of it available
// to this site, so one day of abuse can cost at most a tenth of the month and
// the operator sees it in the log before the rest is gone. The flows behind a
// login (decisions, join requests, password reminders, the profile email
// change) are not charged: only a signed-in person can trigger them.
const (
	anonymousMailBudget = 100
	anonymousMailWindow = 24 * time.Hour
)

// anonymousMailKey is the one key of the budget: it counts the whole site.
const anonymousMailKey = "anonymous-mail"

// chargeAnonymousMail spends one unit of the site-wide budget for an email the
// named flow without login may queue, whether or not one ends up queued (the
// answer must not tell which requests queue). It is the last limiter a flow
// checks, so a request another limiter or the validation refused spends nothing.
// A refusal is logged as an Error, with the action and nothing about the person,
// because it means the budget is spent and the operator should look.
func (a *App) chargeAnonymousMail(action string, now time.Time) bool {
	if a.Limits.AnonymousMail.Allow(anonymousMailKey, now) {
		return true
	}
	a.Log.Error("anonymous email budget spent", "action", action)
	return false
}

// NewApp builds an App from a validated configuration. It panics if the
// embedded static or template tree cannot be read or parsed: both are compiled
// into the binary, so a failure is a programming error, not a runtime
// condition. It also panics for a Config without a Location (config.Load
// always sets one, so a hand-built Config must too) and for a nil store.
func NewApp(cfg config.Config, log *slog.Logger, store domain.Store) *App {
	if cfg.Location == nil {
		panic("web: Config.Location is nil; config.Load always sets it, so a hand-built Config must set it too")
	}
	if store == nil {
		panic("web: Store is nil; cmd/agenda wires the database in")
	}
	static, err := fs.Sub(webfs.Static, "static")
	if err != nil {
		panic(fmt.Sprintf("web: embedded static tree: %v", err))
	}
	assets, err := NewAssets(static)
	if err != nil {
		panic(fmt.Sprintf("web: hashing embedded static files: %v", err))
	}

	templates, err := fs.Sub(webfs.Templates, "templates")
	if err != nil {
		panic(fmt.Sprintf("web: embedded template tree: %v", err))
	}
	render, err := NewRenderer(templates, assets, cfg.Location, log)
	if err != nil {
		panic(fmt.Sprintf("web: embedded templates: %v", err))
	}
	return &App{
		Cfg:    cfg,
		Log:    log,
		Store:  store,
		Now:    func() time.Time { return time.Now().UTC() },
		Assets: assets,
		Render: render,
		Limits: Limits{
			Login:             auth.NewLimiter(10, time.Minute),
			Confirm:           auth.NewLimiter(10, time.Minute),
			Reset:             auth.NewLimiter(10, time.Minute),
			Signup:            auth.NewLimiter(5, time.Hour),
			SignupEmail:       auth.NewLimiter(5, time.Hour),
			Resend:            auth.NewLimiter(5, time.Hour),
			ResendEmail:       auth.NewLimiter(5, time.Hour),
			Forgot:            auth.NewLimiter(5, time.Hour),
			ForgotEmail:       auth.NewLimiter(5, time.Hour),
			ProfileEmail:      auth.NewLimiter(5, time.Hour),
			ProfileEmailEmail: auth.NewLimiter(5, time.Hour),
			Suggestions:       auth.NewLimiter(60, time.Minute),
			PasswordCheck:     auth.NewLimiter(30, time.Minute),
			PasswordFailures:  auth.NewLimiter(5, 15*time.Minute),
			Requests:          auth.NewLimiter(10, time.Hour),
			AnonymousMail:     auth.NewLimiter(anonymousMailBudget, anonymousMailWindow),
		},
	}
}

// Router builds the Gin engine: middleware first, then the routes.
func (a *App) Router() *gin.Engine {
	r := gin.New()

	// gin.New trusts X-Forwarded-For from every peer. Trust only the
	// configured proxies, and only their CF-Connecting-IP header.
	if err := r.SetTrustedProxies(a.Cfg.TrustedProxyCIDRs); err != nil {
		panic(fmt.Sprintf("web: trusted proxies: %v", err)) // config.Load validated them
	}
	r.RemoteIPHeaders = []string{"CF-Connecting-IP"}

	// Gin answers a trailing-slash mismatch ("/healthz/") with a 301 before
	// any middleware runs, which would leave that response without the
	// security headers. Such a path is a plain 404 instead.
	r.RedirectTrailingSlash = false

	// The request log wraps recovery so a recovered panic is logged as a 500.
	// The Origin check runs before any session is looked up.
	r.Use(a.requestLog(), a.recovery(), securityHeaders(), limitBody(maxBodyBytes), a.sameOrigin())

	// Liveness and static files never load a session.
	r.GET("/healthz", healthz)
	static := a.Assets.Handler()
	r.GET("/static/*filepath", static)
	r.HEAD("/static/*filepath", static)

	// Each flow registers its routes from its own routes_<flow>.go file, so
	// flows written in parallel never edit this function. public routes load the
	// session (the page may show who is signed in) but need none; authed routes
	// need a signed-in user whose password has not expired.
	public := r.Group("", a.loadSession())
	authed := public.Group("", a.requireAuth(), a.requireFreshPassword())
	a.calendarRoutes(public, authed)
	a.eventRoutes(public, authed)
	a.eventFormRoutes(public, authed)
	a.dayRoutes(public, authed)
	a.myEventsRoutes(public, authed)
	a.optionsRoutes(public, authed)
	a.signupRoutes(public, authed)
	a.loginRoutes(public, authed)
	a.confirmRoutes(public, authed)
	a.passwordRoutes(public, authed)
	a.resetRoutes(public, authed)
	a.collectivesRoutes(public, authed)
	a.collectiveRoutes(public, authed)
	a.profileRoutes(public, authed)
	a.legalRoutes(public, authed)

	// The site admin's pages sit under /admin on the authed group, so an
	// anonymous visitor is sent to the login page and a signed-in non-admin
	// gets 403.
	admin := authed.Group("/admin", a.requireAdmin())
	a.adminRoutes(admin)
	a.adminManageRoutes(admin)

	return r
}

// healthz answers the liveness probe.
func healthz(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.String(http.StatusOK, "ok")
}

// requestLog logs one line per request: method, path (never the query
// string), status, duration and client IP. No headers, cookies or bodies.
func (a *App) requestLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		a.Log.Info("request",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", c.Writer.Status(),
			"duration_ms", time.Since(start).Milliseconds(),
			"ip", c.ClientIP(),
		)
	}
}

// recovery turns a handler panic into a logged 500 instead of a dropped
// connection. It logs the type of the panic value and the stack, never the
// value: a handler could have built it from request data.
func (a *App) recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if v := recover(); v != nil {
				a.Log.Error("panic recovered", "panic_type", fmt.Sprintf("%T", v), "stack", string(debug.Stack()))
				if !c.Writer.Written() {
					c.String(http.StatusInternalServerError, "erro interno")
				}
				c.Abort()
			}
		}()
		c.Next()
	}
}
