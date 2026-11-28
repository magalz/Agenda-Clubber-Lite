package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/magalz/agenda-clubber-lite/internal/auth"
)

// resetServerRulesHint is the line the reset page shows for the two rules its
// script cannot tick: the page has no e-mail field and no history endpoint.
const resetServerRulesHint = "a senha também precisa ser diferente do seu e-mail e das 2 últimas senhas; isso é conferido quando você envia o formulário."

var checklistRuleAttr = regexp.MustCompile(`class="checklist__item" data-rule="([a-z_]+)"`)

// liveRules is the data-rule of every live item of the checklist in the page.
func liveRules(body string) []string {
	var rules []string
	for _, m := range checklistRuleAttr.FindAllStringSubmatch(body, -1) {
		rules = append(rules, m[1])
	}
	return rules
}

func TestResetChecklistListsOnlyWhatTheClientCanTick(t *testing.T) {
	r := signupApp(t, stubStore{}).Router()
	body := confirmAssertPage(t, serve(r, http.MethodGet, "/senha/redefinir?token=x"), http.StatusOK, "Nova senha", resetServerRulesHint)
	var want []string
	for _, rule := range auth.Rules() {
		if rule != auth.RuleNotEmail {
			want = append(want, string(rule))
		}
	}
	if got := liveRules(body); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("reset page live items %v, want %v", got, want)
	}
}

func TestSignupChecklistKeepsTheEmailRuleAndNoHint(t *testing.T) {
	r := signupApp(t, stubStore{}).Router()
	body := confirmAssertPage(t, serve(r, http.MethodGet, "/cadastro"), http.StatusOK, "Criar conta", `data-email-input="email"`)
	if got, want := len(liveRules(body)), len(passwordChecklist(false)); got != want {
		t.Errorf("signup page has %d live items, want %d", got, want)
	}
	if !strings.Contains(body, `data-rule="not_email"`) {
		t.Error("signup page lost the not_email item")
	}
	if strings.Contains(body, resetServerRulesHint) {
		t.Error("signup page carries the reset page's hint")
	}
}

func TestChangePasswordChecklistKeepsHistory(t *testing.T) {
	body := confirmAssertPage(t, newPasswordEnv(t).show(), http.StatusOK, "Trocar senha", `id="password-history"`)
	var want []string
	for _, rule := range auth.Rules() {
		want = append(want, string(rule))
	}
	if got := liveRules(body); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("change-password page live items %v, want %v", got, want)
	}
}
