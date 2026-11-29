// Command agenda runs the Agenda Clubber Lite service.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // IANA zones for APP_TZ in a container without /usr/share/zoneinfo

	"github.com/gin-gonic/gin"

	"github.com/magalz/agenda-clubber-lite/internal/accounts"
	"github.com/magalz/agenda-clubber-lite/internal/auth"
	"github.com/magalz/agenda-clubber-lite/internal/config"
	"github.com/magalz/agenda-clubber-lite/internal/domain"
	"github.com/magalz/agenda-clubber-lite/internal/mail"
	"github.com/magalz/agenda-clubber-lite/internal/store/mongostore"
	"github.com/magalz/agenda-clubber-lite/internal/web"
)

const (
	shutdownTimeout = 15 * time.Second

	usage = `usage: agenda [command]

commands:
  serve           run the web server (default)
  migrate         create or update the database schema (safe to run again)
  healthcheck     probe the running server's /healthz and exit 0 if it answers 200
  create-admin    create an active admin: --name, --email and --phone, password on stdin
  seed-dev        fill a dev database with sample accounts, collectives and events (APP_ENV=dev, SEED_PASSWORD)
`
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run dispatches the subcommand and returns the process exit code. Each
// subcommand reads only the configuration it uses; only create-admin reads
// stdin (the password).
func run(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		args = []string{"serve"}
	}
	switch {
	case args[0] == "serve" && len(args) == 1:
		return serve(ctx, getenv, stdout, stderr)
	case args[0] == "migrate" && len(args) == 1:
		return migrate(ctx, getenv, stdout, stderr)
	case args[0] == "healthcheck" && len(args) == 1:
		return healthcheck(ctx, getenv, stderr)
	case args[0] == "create-admin":
		return createAdmin(ctx, args[1:], getenv, stdin, stdout, stderr)
	case args[0] == "seed-dev" && len(args) == 1:
		return seedDev(ctx, getenv, stdout, stderr)
	default:
		fmt.Fprint(stderr, usage)
		return 2
	}
}

// openTimeout bounds opening the database and creating its schema; a variable
// so a test can shorten it.
var openTimeout = 30 * time.Second

// healthcheckTimeout bounds one probe; a variable so a test can shorten it.
var healthcheckTimeout = 3 * time.Second

// healthzURL returns the URL a probe inside the container uses to reach the
// server listening on addr (APP_ADDR, config.DefaultAddr when empty): always
// loopback, whatever host the server binds. config.Load accepts port 0 (an
// ephemeral port for a server) but a probe cannot dial it, so it is refused.
func healthzURL(addr string) (string, error) {
	if addr == "" {
		addr = config.DefaultAddr
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", errors.New("APP_ADDR: must be host:port")
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return "", errors.New("APP_ADDR: port must be a number from 1 to 65535")
	}
	return "http://" + net.JoinHostPort("127.0.0.1", port) + "/healthz", nil
}

// healthcheck probes the running server for the container's HEALTHCHECK. It
// reads APP_ADDR only: the full configuration (SMTP, origin) has no bearing on
// whether the server answers, and validating it here would turn a config
// mistake into a second, misleading failure.
func healthcheck(ctx context.Context, getenv func(string) string, stderr io.Writer) int {
	url, err := healthzURL(strings.TrimSpace(getenv("APP_ADDR")))
	if err != nil {
		fmt.Fprintf(stderr, "agenda: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(ctx, healthcheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		fmt.Fprintf(stderr, "agenda: %v\n", err)
		return 1
	}
	// A redirect is not the plain 200 the app answers: report it, do not follow.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(stderr, "agenda: healthcheck: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(stderr, "agenda: healthcheck: %s answered %s\n", url, resp.Status)
		return 1
	}
	return 0
}

// openStore opens the MongoDB store and makes sure its schema is in place, both
// within openTimeout. Its errors are fixed texts, never the driver's: those may
// name the server, and the URI may hold a password. The text of mongostore.Open
// is one of them (it says what failed and holds nothing of the URI), but only its
// text is passed on, not the error: %s, never %w.
func openStore(ctx context.Context, cfg config.MongoConfig) (*mongostore.Store, error) {
	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	store, err := mongostore.Open(ctx, cfg.URI, cfg.DB)
	if err != nil {
		return nil, fmt.Errorf("cannot open the database: %s", err)
	}
	if err := store.EnsureSchema(ctx); err != nil {
		_ = closeStore(store)
		return nil, errors.New("cannot create the database schema")
	}
	return store, nil
}

// closeStore releases the connections on a context of its own, bounded by
// shutdownTimeout: the one serve and migrate ran with may be canceled already.
func closeStore(store *mongostore.Store) error {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return store.Close(ctx)
}

// migrate creates or updates the database schema and exits. It reads the MongoDB
// settings and no other variable, and is safe to run again.
func migrate(ctx context.Context, getenv func(string) string, stdout, stderr io.Writer) int {
	cfg, err := config.LoadMongo(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "agenda: %v\n", err)
		return 1
	}
	store, err := openStore(ctx, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "agenda: migrate: %v\n", err)
		return 1
	}
	if err := closeStore(store); err != nil {
		fmt.Fprintln(stderr, "agenda: migrate: closing the database failed")
	}
	fmt.Fprintln(stdout, "schema ready")
	return 0
}

// serve opens the database, runs the HTTP server and the background jobs (the
// outbox worker, the cleanup of expired sessions and tokens, and the daily
// password reminders and signup purge) until ctx is canceled, then stops the
// server, waits for the jobs and closes the database. It validates the whole
// configuration first.
func serve(ctx context.Context, getenv func(string) string, stdout, stderr io.Writer) int {
	cfg, err := config.Load(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "agenda: %v\n", err)
		return 1
	}
	log := newLogger(cfg, stdout)

	// Before the database: a sender that cannot be built is a settings mistake
	// and needs no connection to report.
	sender, err := newSender(cfg, log)
	if err != nil {
		log.Error("mail sender failed", "err", err)
		return 1
	}

	store, err := openStore(ctx, cfg.Mongo)
	if err != nil {
		log.Error("database failed", "err", err)
		return 1
	}
	// Deferred first, so it runs last: after the server and the background jobs
	// have stopped, and also when the server failed to listen.
	defer func() {
		if err := closeStore(store); err != nil {
			log.Error("closing the database failed")
		}
	}()
	log.Info("database ready", "db", cfg.Mongo.DB)

	// Build the shared dummy hash now, so the first login for an unknown email
	// does not take longer than the ones after it.
	auth.DummyVerify("")

	srv := newServer(cfg, log, store)
	stopJobs := startJobs(ctx, log, store, store.Repos(), cfg.Origin, sender)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	log.Info("starting", "addr", cfg.Addr, "env", cfg.Env, "origin", cfg.Origin)

	code := 0
	select {
	case err := <-errCh: // only a failure: nothing has called Shutdown yet
		log.Error("listen failed", "err", err)
		code = 1
	case <-ctx.Done():
		log.Info("shutting down")
	}

	// One deadline bounds the whole shutdown: the server stops, then the jobs. The
	// database closes after both (the deferred closeStore), so no job uses it later.
	shutdownBy := time.Now().Add(shutdownTimeout)
	shutdownCtx, cancel := context.WithDeadline(context.Background(), shutdownBy)
	defer cancel()
	if code == 0 {
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Error("shutdown failed", "err", err)
			code = 1
		}
	}
	if !stopJobs(time.Until(shutdownBy)) {
		log.Error("background jobs did not stop in time")
	}
	return code
}

// cleanupInterval is how often serve removes expired sessions and tokens; a
// variable so a test can shorten it.
var cleanupInterval = time.Hour

// outboxRetention is how long the cleanup keeps a sent or given-up email (BDR-006).
const outboxRetention = 30 * 24 * time.Hour

// auditRetentionMonths is how many calendar months the cleanup keeps an audit
// entry (LGPD retention period decided by the PO).
const auditRetentionMonths = 12

// dailyInterval is how often serve sends password expiry reminders; a variable
// so a test can shorten it.
var dailyInterval = 24 * time.Hour

// sendPasswordReminders is the service the daily job calls; a variable so a
// test can stand in for it without a database.
var sendPasswordReminders = accounts.SendPasswordReminders

// purgeUnconfirmedSignups is the service the daily job calls; a variable so a
// test can stand in for it without a database.
var purgeUnconfirmedSignups = accounts.PurgeUnconfirmedSignups

// newSender picks how outgoing mail leaves: the drop folder (dev only, which
// config.Load enforces) when MAIL_DROP_DIR is set, else SMTP when SMTP_HOST is
// set, else nothing: a nil sender and one warning. Each logs the kind of sender
// (drop, smtp or none) as the "sender" attribute, and never the relay's host or the
// login: the whole SMTP group would add the username.
func newSender(cfg config.Config, log *slog.Logger) (mail.Sender, error) {
	switch {
	case cfg.MailDropDir != "":
		d, err := mail.NewDropSender(cfg.MailDropDir)
		if err != nil {
			return nil, err
		}
		d.From = cfg.SMTP.From
		log.Info("mail: writing messages to the drop folder", "sender", "drop", "dir", cfg.MailDropDir, "from", d.From)
		return d, nil
	case cfg.SMTP.Host != "":
		s, err := mail.NewSMTPSender(cfg.SMTP)
		if err != nil {
			return nil, err // untyped nil: a nil *SMTPSender in a mail.Sender is not nil
		}
		s.Log = log
		log.Info("mail: sending through SMTP", "sender", "smtp")
		return s, nil
	default:
		log.Warn("email sending disabled: no SMTP_HOST or MAIL_DROP_DIR", "sender", "none")
		return nil, nil
	}
}

// startJobs runs the background jobs until ctx is canceled or stop is called:
// the outbox worker, when there is a sender, the cleanup of expired sessions and
// tokens, and the daily password reminders and signup purge. stop cancels them
// and waits up to timeout for all to return, which includes the message the
// worker has in flight and the write that records its result; it reports whether
// they did. serve calls it before it closes the database, so no job touches the
// store after that.
func startJobs(ctx context.Context, log *slog.Logger, store domain.Store, repos domain.Repos, origin string, sender mail.Sender) (stop func(timeout time.Duration) bool) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	if sender != nil {
		w := &mail.Worker{Outbox: repos.Outbox, Sender: sender, Log: log}
		wg.Go(func() { w.Run(ctx) })
	}
	wg.Go(func() { purgeLoop(ctx, log, repos) })
	wg.Go(func() { dailyLoop(ctx, log, store, origin) })

	return func(timeout time.Duration) bool {
		cancel()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-done:
			return true
		case <-timer.C:
			// An already spent timeout (the server used the deadline up) must not
			// hide jobs that have finished.
			select {
			case <-done:
				return true
			default:
				return false
			}
		}
	}
}

// dailyLoop sends the password expiry reminders and purges unconfirmed signups
// at once and then every dailyInterval, until ctx is canceled. The two are
// independent: a failure of either is logged and the next tick retries. The
// services are idempotent: a retry sends no notice twice and purges nothing
// twice.
func dailyLoop(ctx context.Context, log *slog.Logger, store domain.Store, origin string) {
	ticker := time.NewTicker(dailyInterval)
	defer ticker.Stop()
	for {
		now := time.Now().UTC()
		var n int
		var err error
		if guard(log, "daily-password-reminders", func() { n, err = sendPasswordReminders(ctx, store, origin, now) }) {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				log.Error("daily: password reminders failed", "err", err)
			} else {
				log.Info("daily: password reminders sent", "count", n)
			}
		}
		var purged int
		if guard(log, "daily-unconfirmed-signups", func() { purged, err = purgeUnconfirmedSignups(ctx, store, now) }) {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				// The purge goes on after a failed account, so it returns both.
				log.Error("daily: unconfirmed signups failed", "count", purged, "err", err)
			} else {
				log.Info("daily: unconfirmed signups purged", "count", purged)
			}
		}
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// guard runs fn and reports whether it returned. A panic is logged at Error with
// the job's name, the panic value's Go type and the stack, and the caller goes
// on: a bug in one pass of a job must not take the process down. The value
// itself is never logged: it may be formatted from personal data.
func guard(log *slog.Logger, job string, fn func()) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("job panicked", "job", job, "panic_type", fmt.Sprintf("%T", r), "stack", string(debug.Stack()))
		}
	}()
	fn()
	return true
}

// purgeLoop removes the expired rows at once and then every cleanupInterval,
// until ctx is canceled.
func purgeLoop(ctx context.Context, log *slog.Logger, repos domain.Repos) {
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()
	for {
		guard(log, "cleanup", func() { purgeExpired(ctx, log, repos) })
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// purgeExpired deletes the expired sessions, the used or expired tokens and the
// emails sent or given up more than outboxRetention ago, and the audit entries
// older than auditRetentionMonths. The four are
// independent: a failure of one does not skip the others. Each logs the number it
// removed at Info, also when it is 0, or its failure at Error; a failure caused
// by the shutdown is not logged.
func purgeExpired(ctx context.Context, log *slog.Logger, repos domain.Repos) {
	now := time.Now().UTC()
	sessions, sessionsErr := repos.Sessions.DeleteExpired(ctx, now)
	tokens, tokensErr := repos.Tokens.DeleteExpired(ctx, now)
	emails, emailsErr := repos.Outbox.DeleteFinishedBefore(ctx, now.Add(-outboxRetention))
	audit, auditErr := repos.AuditEntries.DeleteBefore(ctx, now.AddDate(0, -auditRetentionMonths, 0))
	if ctx.Err() != nil {
		return
	}
	if sessionsErr != nil {
		log.Error("cleanup: removing expired sessions failed", "err", sessionsErr)
	} else {
		log.Info("cleanup: expired sessions removed", "count", sessions)
	}
	if tokensErr != nil {
		log.Error("cleanup: removing expired tokens failed", "err", tokensErr)
	} else {
		log.Info("cleanup: expired tokens removed", "count", tokens)
	}
	if emailsErr != nil {
		log.Error("cleanup: removing finished emails failed", "err", emailsErr)
	} else {
		log.Info("cleanup: finished emails removed", "count", emails)
	}
	if auditErr != nil {
		log.Error("cleanup: removing old audit entries failed", "err", auditErr)
	} else {
		log.Info("cleanup: old audit entries removed", "count", audit)
	}
}

// newLogger logs JSON in production and text in development.
func newLogger(cfg config.Config, w io.Writer) *slog.Logger {
	if cfg.IsDev() {
		return slog.New(slog.NewTextHandler(w, nil))
	}
	return slog.New(slog.NewJSONHandler(w, nil))
}

// newServer sets the Gin mode and builds the http.Server with its timeouts. The
// web app reads and writes through store.
func newServer(cfg config.Config, log *slog.Logger, store domain.Store) *http.Server {
	if cfg.IsDev() {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}
	return &http.Server{
		Addr:              cfg.Addr,
		Handler:           web.NewApp(cfg, log, store).Router(),
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelError),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}
