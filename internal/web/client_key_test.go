package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/magalz/agenda-clubber-lite/internal/auth"
)

func TestClientKey(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		want       string
	}{
		{"IPv4 stays whole", "192.0.2.10:4321", "192.0.2.10"},
		{"IPv4-mapped IPv6 is the IPv4 address", "[::ffff:192.0.2.10]:4321", "192.0.2.10"},
		{"IPv6 is its /64 prefix", "[2001:db8:1:2:aaaa:bbbb:cccc:dddd]:4321", "2001:db8:1:2::/64"},
		{"two hosts of one /64 share the key", "[2001:db8:1:2::1]:4321", "2001:db8:1:2::/64"},
		{"another /64 has another key", "[2001:db8:1:3::1]:4321", "2001:db8:1:3::/64"},
		{"no address is still not an empty key", "", "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			c.Request.RemoteAddr = tt.remoteAddr
			if got := clientKey(c); got != tt.want {
				t.Errorf("clientKey = %q, want %q", got, tt.want)
			}
		})
	}
}

// clientAction is one rate-limited route that answers 429 once the limiter of
// its action refuses the client address.
type clientAction struct {
	name    string
	limiter func(*App) **auth.Limiter // the per-IP limiter of this action
	send    func(r http.Handler, ip string) int
}

func formFrom(target, body string) func(http.Handler, string) int {
	return func(r http.Handler, ip string) int {
		return post(r, target, body, header("CF-Connecting-IP", ip)).Code
	}
}

func clientActions() []clientAction {
	return []clientAction{
		{"login", func(a *App) **auth.Limiter { return &a.Limits.Login }, formFrom("/entrar", url.Values{"email": {"a@example.com"}}.Encode())},
		{"signup", func(a *App) **auth.Limiter { return &a.Limits.Signup }, formFrom("/cadastro", "name=x")},
		{"resend", func(a *App) **auth.Limiter { return &a.Limits.Resend }, formFrom("/confirmar/reenviar", "email=")},
		{"forgot", func(a *App) **auth.Limiter { return &a.Limits.Forgot }, formFrom("/senha/esqueci", "email=")},
		{"confirm", func(a *App) **auth.Limiter { return &a.Limits.Confirm }, formFrom("/confirmar", "token=x")},
		{"confirm email change", func(a *App) **auth.Limiter { return &a.Limits.Confirm }, formFrom("/confirmar-email", "token=x")},
		{"reset", func(a *App) **auth.Limiter { return &a.Limits.Reset }, formFrom("/senha/redefinir", "token=x")},
		{"suggestions", func(a *App) **auth.Limiter { return &a.Limits.Suggestions }, func(r http.Handler, ip string) int {
			return serve(r, http.MethodGet, "/coletivos/sugestoes?q=abc", header("CF-Connecting-IP", ip)).Code
		}},
	}
}

func TestClientKeyLimitsOnePrefixTogether(t *testing.T) {
	for _, act := range clientActions() {
		t.Run(act.name, func(t *testing.T) {
			app := signupApp(t, stubStore{})
			*act.limiter(app) = auth.NewLimiter(1, time.Hour)
			r := app.Router()

			if code := act.send(r, "2001:db8:1:2::1"); code == http.StatusTooManyRequests {
				t.Fatalf("first request: status = %d, want it allowed", code)
			}
			if code := act.send(r, "2001:db8:1:2:ffff:ffff:ffff:ffff"); code != http.StatusTooManyRequests {
				t.Errorf("another address of the same /64: status = %d, want 429", code)
			}
			if code := act.send(r, "2001:db8:1:3::1"); code == http.StatusTooManyRequests {
				t.Errorf("another /64: status = %d, want it allowed", code)
			}
			// IPv4 keeps one key per address.
			if code := act.send(r, "198.51.100.1"); code == http.StatusTooManyRequests {
				t.Errorf("first IPv4 address: status = %d, want it allowed", code)
			}
			if code := act.send(r, "198.51.100.1"); code != http.StatusTooManyRequests {
				t.Errorf("same IPv4 address again: status = %d, want 429", code)
			}
			if code := act.send(r, "198.51.100.2"); code == http.StatusTooManyRequests {
				t.Errorf("another IPv4 address: status = %d, want it allowed", code)
			}
		})
	}
}

func TestProfileEmailChangeLimitsOnePrefixTogether(t *testing.T) {
	e := newProfileEnv(t)
	e.app.Limits.ProfileEmail = auth.NewLimiter(1, time.Hour)

	from := func(ip string) int {
		return e.askEmail(profileNewEmail, header("CF-Connecting-IP", ip)).Code
	}
	if code := from("2001:db8:1:2::1"); code == http.StatusTooManyRequests {
		t.Fatalf("first request: status = %d, want it allowed", code)
	}
	if code := from("2001:db8:1:2::2"); code != http.StatusTooManyRequests {
		t.Errorf("another address of the same /64: status = %d, want 429", code)
	}
	if code := from("2001:db8:1:3::1"); code == http.StatusTooManyRequests {
		t.Errorf("another /64: status = %d, want it allowed", code)
	}
}

// Filling the table of one action with distinct clients must not refuse a new
// client on another action.
func TestFullTableOfOneActionDoesNotRefuseAnother(t *testing.T) {
	actions := []clientAction{}
	for _, act := range clientActions() {
		if act.name != "confirm email change" { // shares the table of confirm
			actions = append(actions, act)
		}
	}
	for _, full := range actions {
		t.Run(full.name, func(t *testing.T) {
			app := signupApp(t, stubStore{})
			l := *full.limiter(app)
			for i := 0; i < auth.LimiterMaxKeys; i++ {
				l.Allow(fmt.Sprintf("flood:%d", i), webTestNow)
			}
			r := app.Router()
			if code := full.send(r, "198.51.100.7"); code != http.StatusTooManyRequests {
				t.Fatalf("%s with a full table: status = %d, want 429 (fail closed)", full.name, code)
			}
			for _, other := range actions {
				if other.name == full.name {
					continue
				}
				if code := other.send(r, "198.51.100.7"); code == http.StatusTooManyRequests {
					t.Errorf("%s refused a new client because the %s table is full", other.name, full.name)
				}
			}
		})
	}
}

func TestLimitsHaveOneTablePerAction(t *testing.T) {
	l := newTestApp(t).Limits
	seen := map[*auth.Limiter]string{}
	for name, lim := range map[string]*auth.Limiter{
		"Login": l.Login, "Confirm": l.Confirm, "Reset": l.Reset,
		"Signup": l.Signup, "SignupEmail": l.SignupEmail,
		"Resend": l.Resend, "ResendEmail": l.ResendEmail,
		"Forgot": l.Forgot, "ForgotEmail": l.ForgotEmail,
		"ProfileEmail": l.ProfileEmail, "ProfileEmailEmail": l.ProfileEmailEmail,
		"Suggestions": l.Suggestions, "PasswordCheck": l.PasswordCheck, "PasswordFailures": l.PasswordFailures, "Requests": l.Requests,
	} {
		if lim == nil {
			t.Errorf("%s is nil", name)
			continue
		}
		if prev, dup := seen[lim]; dup {
			t.Errorf("%s and %s share one table", prev, name)
		}
		seen[lim] = name
	}
}
