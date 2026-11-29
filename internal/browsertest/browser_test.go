//go:build browser

package browsertest

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/magalz/agenda-clubber-lite/internal/auth"
	"github.com/magalz/agenda-clubber-lite/internal/config"
	"github.com/magalz/agenda-clubber-lite/internal/domain"
	"github.com/magalz/agenda-clubber-lite/internal/store/mongotest"
	"github.com/magalz/agenda-clubber-lite/internal/web"
)

func TestBrowserCalendarAndShell(t *testing.T) {
	store := mongotest.New(t)
	loc, err := time.LoadLocation(config.DefaultTZ)
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	eventName := "Noite Subgrave Browser"
	seedFixture(t, store, now, loc, eventName)

	srv := startApp(t, store, loc, func() time.Time { return now })

	var (
		mu       sync.Mutex
		jsErrors []string
	)
	browserCtx := newBrowser(t, chromedp.WithListener(func(ev any) {
		switch e := ev.(type) {
		case *runtime.EventExceptionThrown:
			mu.Lock()
			jsErrors = append(jsErrors, fmt.Sprintf("exception: %s", e.ExceptionDetails.Text))
			mu.Unlock()
		case *cdplog.EventEntryAdded:
			if e.Entry.Level == cdplog.EntryLevel("error") {
				mu.Lock()
				jsErrors = append(jsErrors, fmt.Sprintf("console[%s]: %s", e.Entry.Source, e.Entry.Text))
				mu.Unlock()
			}
		}
	}))

	ctx, timeoutCancel := context.WithTimeout(browserCtx, 60*time.Second)
	t.Cleanup(timeoutCancel)

	err = chromedp.Do(ctx,
		chromedp.Func(func(ctx context.Context, _ *chromedp.Target) error {
			_, err := chromedp.Call(ctx, cdplog.Enable, cdp.Empty{})
			return err
		}),
		chromedp.EmulateViewport(1280, 800),
		chromedp.Navigate(srv.URL+"/entrar"),
		chromedp.WaitVisible(`#email`),
		chromedp.SendKeys(`#email`, "admin@example.com"),
		chromedp.SendKeys(`#senha`, "S3nha!Forte#Browser"),
		chromedp.Click(`button[type="submit"]`),
		chromedp.WaitVisible(`[x-data="calendarPage"].calendar-page--js`),
	)
	if err != nil {
		t.Fatalf("login and load calendar: %v", err)
	}

	desktopOverflow, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.documentElement.scrollWidth > document.documentElement.clientWidth`))
	if err != nil {
		t.Fatalf("check desktop overflow: %v", err)
	}
	if desktopOverflow {
		t.Error("horizontal overflow detected at 1280x800")
	}

	err = chromedp.Do(ctx,
		chromedp.WaitVisible(`a.calendar__chip`),
		chromedp.Click(`a.calendar__chip`),
		chromedp.WaitVisible(`dialog#evento-sheet[open] .sheet__body h2`),
	)
	if err != nil {
		t.Fatalf("open event sheet: %v", err)
	}

	sheetText, err := chromedp.Run(ctx, chromedp.Text(`dialog#evento-sheet .sheet__body`))
	if err != nil {
		t.Fatalf("read event sheet: %v", err)
	}
	if !strings.Contains(sheetText, eventName) {
		t.Errorf("expected sheet to contain %q, got %q", eventName, sheetText)
	}

	if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
		t.Fatalf("escape event sheet: %v", err)
	}
	sheetClosed, err := chromedp.Run(ctx, chromedp.Poll[bool](`!document.getElementById('evento-sheet').open`, chromedp.WithPollingInterval(50*time.Millisecond)))
	if err != nil || !sheetClosed {
		t.Errorf("expected dialog#evento-sheet to close on Escape: closed=%v err=%v", sheetClosed, err)
	}

	if err := chromedp.Do(ctx, chromedp.EmulateViewport(375, 812, chromedp.EmulateMobile)); err != nil {
		t.Fatalf("emulate mobile viewport: %v", err)
	}
	mobileOverflow, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.documentElement.scrollWidth > document.documentElement.clientWidth`))
	if err != nil {
		t.Fatalf("check mobile overflow: %v", err)
	}
	if mobileOverflow {
		t.Error("horizontal overflow detected at 375x812")
	}

	err = chromedp.Do(ctx,
		chromedp.WaitVisible(`button[aria-controls="menu-lateral"]`),
		chromedp.Click(`button[aria-controls="menu-lateral"]`),
	)
	if err != nil {
		t.Fatalf("open mobile drawer: %v", err)
	}
	mainInertOpen, err := chromedp.Run(ctx, chromedp.Poll[bool](`document.getElementById('conteudo').inert === true`, chromedp.WithPollingInterval(50*time.Millisecond)))
	if err != nil || !mainInertOpen {
		t.Errorf("expected main.inert === true when mobile drawer open: inert=%v err=%v", mainInertOpen, err)
	}

	if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.Escape)); err != nil {
		t.Fatalf("escape mobile drawer: %v", err)
	}
	mainInertClosed, err := chromedp.Run(ctx, chromedp.Poll[bool](`document.getElementById('conteudo').inert === false`, chromedp.WithPollingInterval(50*time.Millisecond)))
	if err != nil || !mainInertClosed {
		t.Errorf("expected main.inert === false when mobile drawer closed: inert=%v err=%v", mainInertClosed, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(jsErrors) > 0 {
		t.Errorf("browser JS/CSP errors:\n%s", strings.Join(jsErrors, "\n"))
	}
}

// TestBrowserResetChecklistLeavesNoUnmetItem types a valid password on the reset
// page (a GET never reads the token) and checks that every live item is ticked.
func TestBrowserResetChecklistLeavesNoUnmetItem(t *testing.T) {
	store := mongotest.New(t)
	loc, err := time.LoadLocation(config.DefaultTZ)
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	srv := startApp(t, store, loc, nil)
	ctx, timeoutCancel := context.WithTimeout(newBrowser(t), 60*time.Second)
	t.Cleanup(timeoutCancel)

	const pw = "UatResetSenha!2026#88"
	if err := chromedp.Do(ctx,
		chromedp.Navigate(srv.URL+"/senha/redefinir?token=x"),
		chromedp.WaitVisible(`#password`),
		chromedp.SendKeys(`#password`, pw),
		chromedp.SendKeys(`#password_confirm`, pw),
	); err != nil {
		t.Fatalf("fill the reset form: %v", err)
	}
	ok, err := chromedp.Run(ctx, chromedp.Poll[bool](
		`(() => { const li = document.querySelectorAll('#password-checklist li[data-rule]'); return li.length > 0 && [...li].every(i => i.classList.contains('is-ok')); })()`,
		chromedp.WithPollingInterval(50*time.Millisecond)))
	if err != nil || !ok {
		t.Errorf("expected every live item ticked: ok=%v err=%v", ok, err)
	}
}

// TestBrowserSignupAcceptanceUnlocksAtTheEndOfTheText checks the termsAccept component: the box starts disabled
// with its hint showing, a scroll to the end of the legal text enables it and hides the hint, and the sign-up then
// goes through.
func TestBrowserSignupAcceptanceUnlocksAtTheEndOfTheText(t *testing.T) {
	store := mongotest.New(t)
	loc, err := time.LoadLocation(config.DefaultTZ)
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	srv := startApp(t, store, loc, nil)
	ctx, timeoutCancel := context.WithTimeout(newBrowser(t), 60*time.Second)
	t.Cleanup(timeoutCancel)

	const (
		box  = `input[name="aceite"]`
		hint = `#aceite-hint`
	)
	if err := chromedp.Do(ctx,
		chromedp.EmulateViewport(1280, 800),
		chromedp.Navigate(srv.URL+"/cadastro"),
		chromedp.WaitVisible(hint),
	); err != nil {
		t.Fatalf("open the sign-up page: %v", err)
	}
	disabled, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.querySelector('`+box+`').disabled`))
	if err != nil || !disabled {
		t.Fatalf("the box must start disabled: disabled=%v err=%v", disabled, err)
	}
	scrolls, err := chromedp.Run(ctx, chromedp.Evaluate[bool](
		`(() => { const r = document.querySelector('.terms-scroll'); return r.scrollHeight > r.clientHeight && getComputedStyle(r).overflowY === 'auto'; })()`))
	if err != nil || !scrolls {
		t.Fatalf("the legal region must scroll inside the page: scrolls=%v err=%v", scrolls, err)
	}

	// Halfway is not the end.
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(() => { const r = document.querySelector('.terms-scroll'); r.scrollTop = (r.scrollHeight - r.clientHeight) / 2; return true; })()`)); err != nil {
		t.Fatalf("scroll halfway: %v", err)
	}
	if err := chromedp.Do(ctx, chromedp.Sleep(200*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	disabled, err = chromedp.Run(ctx, chromedp.Evaluate[bool](`document.querySelector('`+box+`').disabled`))
	if err != nil || !disabled {
		t.Fatalf("the box must stay disabled halfway: disabled=%v err=%v", disabled, err)
	}

	if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(() => { const r = document.querySelector('.terms-scroll'); r.scrollTop = r.scrollHeight; return true; })()`)); err != nil {
		t.Fatalf("scroll to the end: %v", err)
	}
	enabled, err := chromedp.Run(ctx, chromedp.Poll[bool](`!document.querySelector('`+box+`').disabled`, chromedp.WithPollingInterval(50*time.Millisecond)))
	if err != nil || !enabled {
		t.Fatalf("the box must enable at the end of the text: enabled=%v err=%v", enabled, err)
	}
	hintHidden, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.querySelector('`+hint+`').hidden`))
	if err != nil || !hintHidden {
		t.Errorf("the hint must hide once the box is enabled: hidden=%v err=%v", hintHidden, err)
	}
	// Once enabled it stays enabled, even scrolled back to the top.
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(() => { document.querySelector('.terms-scroll').scrollTop = 0; return true; })()`)); err != nil {
		t.Fatalf("scroll back to the top: %v", err)
	}
	if err := chromedp.Do(ctx, chromedp.Sleep(200*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	stays, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`!document.querySelector('`+box+`').disabled`))
	if err != nil || !stays {
		t.Errorf("the box must stay enabled: enabled=%v err=%v", stays, err)
	}

	const pw = "UatSignupSenha!2026#77"
	if err := chromedp.Do(ctx,
		chromedp.SendKeys(`#name`, "Pessoa Browser"),
		chromedp.SendKeys(`#email`, "pessoa@example.com"),
		chromedp.SendKeys(`#phone`, "85999990001"),
		chromedp.SendKeys(`#password`, pw),
		chromedp.SendKeys(`#password_confirm`, pw),
		chromedp.Click(`input[name="collective_kind"][value="coletivo"]`),
		chromedp.SendKeys(`#collective_name`, "Coletivo Novo Browser"),
		chromedp.Click(`input[name="role"][value="owner"]`),
		chromedp.Click(box),
		chromedp.Click(`button[type="submit"]`),
		// The form page has an h1.panel__title too: wait for the form to go, so the title read below runs
		// on the page the POST answers and not on the one that is navigating away.
		chromedp.WaitNotPresent(`form[action="/cadastro"]`),
		chromedp.WaitVisible(`h1.panel__title`),
	); err != nil {
		t.Fatalf("fill and submit the sign-up: %v", err)
	}
	title, err := chromedp.Run(ctx, chromedp.Poll[string](`document.querySelector('h1.panel__title').textContent.trim() === 'Confira seu e-mail' ? 'Confira seu e-mail' : ''`, chromedp.WithPollingInterval(50*time.Millisecond)))
	if err != nil || title != "Confira seu e-mail" {
		t.Errorf("the sign-up should end on the check-your-email page: title=%q err=%v", title, err)
	}
}

// TestBrowserLegalPagesDoNotOverflowAtPhoneWidth: at 375px nothing widens the page; the tables scroll inside
// their wrapper.
func TestBrowserLegalPagesDoNotOverflowAtPhoneWidth(t *testing.T) {
	store := mongotest.New(t)
	loc, err := time.LoadLocation(config.DefaultTZ)
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	srv := startApp(t, store, loc, nil)
	ctx, timeoutCancel := context.WithTimeout(newBrowser(t), 60*time.Second)
	t.Cleanup(timeoutCancel)

	if err := chromedp.Do(ctx, chromedp.EmulateViewport(375, 812)); err != nil {
		t.Fatalf("emulate a 375px viewport: %v", err)
	}
	for _, path := range []string{"/cadastro", "/termos", "/privacidade"} {
		if err := chromedp.Do(ctx, chromedp.Navigate(srv.URL+path), chromedp.WaitVisible(`footer`)); err != nil {
			t.Fatalf("open %s: %v", path, err)
		}
		over, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.documentElement.scrollWidth > document.documentElement.clientWidth`))
		if err != nil {
			t.Fatalf("check %s: %v", path, err)
		}
		if over {
			t.Errorf("horizontal overflow on %s at 375x812", path)
		}
	}
}

// startApp serves the app on a test server whose URL is its Origin; a non-nil
// now replaces the app's clock.
func startApp(t *testing.T, store domain.Store, loc *time.Location, now func() time.Time) *httptest.Server {
	t.Helper()
	cfg := config.Config{Env: "dev", Addr: ":0", Location: loc}
	app := web.NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), store)
	if now != nil {
		app.Now = now
	}
	srv := httptest.NewServer(nil)
	app.Cfg.Origin = srv.URL
	srv.Config.Handler = app.Router()
	t.Cleanup(srv.Close)
	return srv
}

// newBrowser starts a headless Chrome and returns its context.
func newBrowser(t *testing.T, opts ...chromedp.ContextOption) context.Context {
	t.Helper()
	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", true),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("disable-dev-shm-usage", true),
	)
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), allocOpts...)
	t.Cleanup(allocCancel)
	ctx, cancel := chromedp.NewContext(allocCtx, opts...)
	t.Cleanup(cancel)
	return ctx
}

func seedFixture(t *testing.T, store domain.Store, now time.Time, loc *time.Location, eventName string) {
	t.Helper()
	ctx := context.Background()
	r := store.Repos()

	hash, err := auth.HashPassword("S3nha!Forte#Browser")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	user := domain.User{
		Name:              "Admin Browser",
		Email:             "admin@example.com",
		Phone:             "85999990000",
		PhoneIsWhatsApp:   true,
		PasswordHash:      hash,
		PasswordChangedAt: now,
		Status:            domain.UserStatusActive,
		IsAdmin:           true,
		EmailVerifiedAt:   &now,
		ApprovedAt:        &now,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := r.Users.Create(ctx, &user); err != nil {
		t.Fatalf("create user: %v", err)
	}

	collective := domain.Collective{
		Name:       "Coletivo Browser",
		NameKey:    domain.NameKey("Coletivo Browser"),
		Kind:       domain.CollectiveKindColetivo,
		Status:     domain.CollectiveStatusApproved,
		CreatedBy:  user.ID,
		ApprovedBy: user.ID,
		ApprovedAt: &now,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := r.Collectives.Create(ctx, &collective); err != nil {
		t.Fatalf("create collective: %v", err)
	}

	membership := domain.Membership{
		UserID:          user.ID,
		CollectiveID:    collective.ID,
		Role:            domain.RoleOwner,
		Status:          domain.MembershipStatusApproved,
		AdminApprovedBy: user.ID,
		AdminApprovedAt: &now,
		OwnerApprovedBy: user.ID,
		OwnerApprovedAt: &now,
		RequestedAt:     now,
		DecidedAt:       &now,
	}
	if err := r.Memberships.Create(ctx, membership); err != nil {
		t.Fatalf("create membership: %v", err)
	}

	localNow := now.In(loc)
	startsAt := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 22, 0, 0, 0, loc).UTC()
	event := domain.Event{
		CollectiveID: collective.ID,
		Name:         eventName,
		Type:         domain.EventTypeFesta,
		StartsAt:     startsAt,
		DurationMin:  240,
		Free:         true,
		Style:        "Techno",
		State:        "CE",
		City:         "Fortaleza",
		Venue:        "Galpão Central",
		CreatedBy:    user.ID,
		UpdatedBy:    user.ID,
		CreatedAt:    now,
		UpdatedAt:    now,
		Version:      1,
	}
	if err := r.Events.Create(ctx, &event); err != nil {
		t.Fatalf("create event: %v", err)
	}
}
