package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/magalz/agenda-clubber-lite/internal/auth"
	"github.com/magalz/agenda-clubber-lite/internal/domain"
)

// budgetEnv is an App on a database of its own whose anonymous email budget
// allows one charge, so the first request of a flow spends it.
type budgetEnv struct {
	app   *App
	store domain.Store
	logs  *bytes.Buffer
}

func newBudgetEnv(t *testing.T) budgetEnv {
	t.Helper()
	app, store := signupStoreApp(t)
	logs := captureLogs(app)
	app.Limits.AnonymousMail = auth.NewLimiter(1, 24*time.Hour)
	return budgetEnv{app: app, store: store, logs: logs}
}

// refusals are the Error lines that say the anonymous budget is spent.
func (e budgetEnv) refusals(t *testing.T) []map[string]any {
	t.Helper()
	var found []map[string]any
	for _, m := range logLines(t, e.logs) {
		if m["msg"] == "anonymous email budget spent" {
			if m["level"] != "ERROR" {
				t.Errorf("level = %v, want ERROR", m["level"])
			}
			if len(m) != 4 { // time, level, msg, action
				t.Errorf("refusal line has more than the action: %v", m)
			}
			found = append(found, m)
		}
	}
	return found
}

func (e budgetEnv) wantOneRefusal(t *testing.T, action string, secrets ...string) {
	t.Helper()
	got := e.refusals(t)
	if len(got) != 1 || got[0]["action"] != action {
		t.Fatalf("refusal lines = %v, want one for action %q", got, action)
	}
	line, _ := json.Marshal(got[0])
	for _, s := range secrets {
		if strings.Contains(string(line), s) {
			t.Errorf("the refusal line holds %q: %s", s, line)
		}
	}
}

func (e budgetEnv) outbox(t *testing.T) []domain.OutboxMessage {
	t.Helper()
	return confirmOutbox(t, e.store)
}

func TestAnonymousMailBudgetStopsSignup(t *testing.T) {
	e := newBudgetEnv(t)
	r := e.app.Router()
	first := signupPost(r, signupValues(), "198.51.100.1")
	if first.Code != http.StatusSeeOther {
		t.Fatalf("first signup: status = %d, want 303", first.Code)
	}

	// Another client, another email, another collective: the budget is global.
	other := signupValues(func(v url.Values) {
		v.Set("email", "bia@example.com")
		v.Set("collective_name", "Outro Coletivo")
	})
	rec := signupPost(r, other, "203.0.113.9")
	body := confirmAssertPage(t, rec, http.StatusTooManyRequests, "Criar conta", msgTooMany, `role="alert"`)
	if strings.Contains(body, signupPassword) {
		t.Error("the 429 page carries a typed password")
	}
	if _, err := e.store.Repos().Users.ByEmail(context.Background(), "bia@example.com"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("ByEmail after the refusal: err = %v, want ErrNotFound", err)
	}
	if msgs := e.outbox(t); len(msgs) != 1 {
		t.Errorf("%d queued emails, want only the first signup's", len(msgs))
	}
	e.wantOneRefusal(t, "signup", "bia@example.com", "203.0.113.9", "198.51.100")
}

func TestAnonymousMailBudgetIsChargedAfterSignupValidation(t *testing.T) {
	e := newBudgetEnv(t)
	r := e.app.Router()
	if rec := signupPost(r, signupValues(signupInvalid), "198.51.100.1"); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid signup: status = %d, want 422", rec.Code)
	}
	if rec := signupPost(r, signupValues(), "198.51.100.2"); rec.Code != http.StatusSeeOther {
		t.Errorf("valid signup after an invalid one: status = %d, want 303 (an invalid post spends no budget)", rec.Code)
	}
	if got := e.refusals(t); len(got) != 0 {
		t.Errorf("refusal lines = %v, want none", got)
	}
}

func TestAnonymousMailBudgetIsNotSpentByARefusedClient(t *testing.T) {
	e := newBudgetEnv(t)
	e.app.Limits.Forgot = auth.NewLimiter(1, time.Hour)
	r := e.app.Router()
	resetForgot(r, "a@example.com", "198.51.100.1")               // spends the budget
	e.app.Limits.AnonymousMail = auth.NewLimiter(1, 24*time.Hour) // fresh budget
	resetForgot(r, "b@example.com", "198.51.100.1")               // the client limiter refuses: no charge
	if rec := resetForgot(r, "c@example.com", "198.51.100.2"); rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200: a request the client limiter refused must not spend the budget", rec.Code)
	}
}

func TestAnonymousMailBudgetStopsResend(t *testing.T) {
	e := newBudgetEnv(t)
	r := e.app.Router()
	confirmPendingUser(t, e.store, "ana@example.com")
	confirmPendingUser(t, e.store, "bia@example.com")
	if rec := confirmResend(r, "ana@example.com", "198.51.100.1"); rec.Code != http.StatusOK {
		t.Fatalf("first resend: status = %d, want 200", rec.Code)
	}
	rec := confirmResend(r, "bia@example.com", "203.0.113.9")
	body := confirmAssertPage(t, rec, http.StatusTooManyRequests, "Confirmar e-mail", msgTooMany, `role="alert"`)
	if strings.Contains(body, confirmSentText) {
		t.Error("the 429 page says a link was sent")
	}
	msgs := e.outbox(t)
	if len(msgs) != 1 || msgs[0].To != "ana@example.com" {
		t.Errorf("outbox = %+v, want only the first resend", msgs)
	}
	e.wantOneRefusal(t, "resend", "bia@example.com", "203.0.113.9", "198.51.100")
}

func TestAnonymousMailBudgetStopsForgotPassword(t *testing.T) {
	e := newBudgetEnv(t)
	r := e.app.Router()
	resetUser(t, e.store)
	insertWebUser(t, e.store, "bia@example.com")
	if rec := resetForgot(r, resetEmail, "198.51.100.1"); rec.Code != http.StatusOK {
		t.Fatalf("first request: status = %d, want 200", rec.Code)
	}
	rec := resetForgot(r, "bia@example.com", "203.0.113.9")
	body := confirmAssertPage(t, rec, http.StatusTooManyRequests, "Esqueci a senha", msgTooMany, `role="alert"`)
	if strings.Contains(body, resetForgotText) {
		t.Error("the 429 page says a link was sent")
	}
	msgs := e.outbox(t)
	if len(msgs) != 1 || msgs[0].To != resetEmail {
		t.Errorf("outbox = %+v, want only the first request", msgs)
	}
	e.wantOneRefusal(t, "forgot", "bia@example.com", "203.0.113.9", "198.51.100")
}

// A request that queues nothing is charged too: the handler must not reveal
// which requests queue an email.
func TestAnonymousMailBudgetIsChargedWhetherOrNotAnEmailIsQueued(t *testing.T) {
	e := newBudgetEnv(t)
	r := e.app.Router()
	if rec := resetForgot(r, "ninguem@example.com", "198.51.100.1"); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec := resetForgot(r, "outro@example.com", "198.51.100.2"); rec.Code != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429", rec.Code)
	}
}

func TestAnonymousMailBudgetDoesNotStopFlowsBehindALogin(t *testing.T) {
	e := newProfileEnv(t)
	e.app.Limits.AnonymousMail = auth.NewLimiter(1, 24*time.Hour)
	r := e.r
	if rec := resetForgot(r, "a@example.com", "198.51.100.1"); rec.Code != http.StatusOK {
		t.Fatalf("forgot: status = %d, want 200", rec.Code)
	}
	if rec := resetForgot(r, "b@example.com", "198.51.100.2"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("budget not spent: status = %d, want 429", rec.Code)
	}
	profileWantRedirect(t, e.askEmail(profileNewEmail), profilePath+"?msg="+msgEmailPending)
	if msgs := profileOutbox(t, e.store); len(msgs) != 2 {
		t.Errorf("%d queued emails, want the confirmation and the notice of the profile change", len(msgs))
	}
}
