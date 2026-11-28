package web

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/magalz/agenda-clubber-lite/internal/domain"
	webfs "github.com/magalz/agenda-clubber-lite/web"
)

// The signup page's script hooks: the phone mask, the live password checklist
// and the collective autocomplete. The scripts themselves run in a browser;
// these tests pin the markup they rely on, the CSP-build rules the markup must
// follow, and that the page still posts without JavaScript.

// signupUIBody is the signup page as an anonymous visitor gets it.
func signupUIBody(t *testing.T) string {
	t.Helper()
	rec := serve(signupApp(t, stubStore{}).Router(), http.MethodGet, "/cadastro")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /cadastro: status = %d, body %q", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// signupUIAppJS is the shipped web/static/js/app.js.
func signupUIAppJS(t *testing.T) string {
	t.Helper()
	data, err := fs.ReadFile(webfs.Static, "static/js/app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	return string(data)
}

// signupPicker is the collectivePicker component of app.js, from its registration to the factory's closing
// "    });". The checks below read only it: a string the module's constants or the other components also hold
// would pass them whatever the picker does.
func signupPicker(t *testing.T, js string) string {
	t.Helper()
	picker := regexp.MustCompile(`(?s)Alpine\.data\('collectivePicker'.*?\n    \}\);`).FindString(js)
	if picker == "" {
		t.Fatalf("app.js has no collectivePicker component (Alpine.data('collectivePicker', ...) closed at 4 spaces)")
	}
	return picker
}

// signupPickerMethod is the method of collectivePicker called name (indented by 8 spaces), from its signature
// to its closing brace.
func signupPickerMethod(t *testing.T, js, name string) string {
	t.Helper()
	method := regexp.MustCompile(`(?s)\n        (?:async )?` + regexp.QuoteMeta(name) + `\(.*?\n        \},\n`).FindString(signupPicker(t, js))
	if method == "" {
		t.Fatalf("collectivePicker has no %s method", name)
	}
	return method
}

// signupRefill is the top-level refill helper of app.js, from its signature to its closing brace.
func signupRefill(t *testing.T, js string) string {
	t.Helper()
	refill := regexp.MustCompile(`(?s)async function refill\(.*?\n  \}\n`).FindString(js)
	if refill == "" {
		t.Fatalf("app.js has no async refill helper")
	}
	return refill
}

// alpineAttr matches an Alpine directive or binding attribute and its value.
var alpineAttr = regexp.MustCompile(`\s(x-[a-z][a-z0-9.:-]*|@[a-z][a-z0-9.:-]*|:[a-z][a-z0-9-]*)="([^"]*)"`)

// alpineName is the only expression the Alpine CSP build evaluates here: the
// name of a property or method registered with Alpine.data().
var alpineName = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// renderPartial executes a partial the way a handler does.
func renderPartial(t *testing.T, app *App, name string, data any) string {
	t.Helper()
	defer func() {
		t.Helper()
		if v := recover(); v != nil {
			t.Fatalf("render %s: %v", name, v)
		}
	}()
	c, rec := newCtx()
	app.Render.Partial(c, http.StatusOK, name, data)
	if rec.Code != http.StatusOK {
		t.Fatalf("render %s: status = %d, body %q", name, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func TestSignupUIMarkup(t *testing.T) {
	body := signupUIBody(t)

	t.Run("no CSP violations", func(t *testing.T) {
		if v := cspViolations(body); len(v) > 0 {
			t.Errorf("%s in:\n%s", strings.Join(v, "; "), body)
		}
	})

	t.Run("Alpine expressions are plain names of registered components", func(t *testing.T) {
		js := signupUIAppJS(t)
		attrs := alpineAttr.FindAllStringSubmatch(body, -1)
		if len(attrs) == 0 {
			t.Fatal("the page has no Alpine attribute")
		}
		for _, a := range attrs {
			if !alpineName.MatchString(a[2]) {
				t.Errorf("%s=%q is not a plain name: the Alpine CSP build cannot evaluate it", a[1], a[2])
			}
			if a[1] == "x-data" && !strings.Contains(js, "Alpine.data('"+a[2]+"'") {
				t.Errorf("x-data=%q is not registered with Alpine.data() in app.js", a[2])
			}
		}
	})

	t.Run("the three components", func(t *testing.T) {
		for _, name := range []string{"phoneMask", "passwordFields", "collectivePicker"} {
			if got := strings.Count(body, `x-data="`+name+`"`); got != 1 {
				t.Errorf(`%d x-data="%s", want 1`, got, name)
			}
		}
		if tag := signupInput(t, body, "phone", ""); !strings.Contains(tag, `x-data="phoneMask"`) {
			t.Errorf("phone input %s is not the phoneMask component", tag)
		}
		// The picker spans the kind radios, the name, the hidden id, the suggestions and the role radios.
		inOrder(t, body,
			`x-data="collectivePicker"`, `name="collective_kind"`, `name="collective_name"`, `name="collective_id"`,
			`id="collective-suggestions-box"`, `name="role"`, "[→] CRIAR CONTA",
		)
		// The password component spans both inputs, the live message and the checklist.
		inOrder(t, body, `x-data="passwordFields"`, `name="password"`, `name="password_confirm"`, `aria-live="polite"`, `id="password-checklist"`)
	})

	t.Run("collective name is a combobox", func(t *testing.T) {
		tag := signupInput(t, body, "collective_name", "")
		for _, want := range []string{
			` id="collective_name"`, `role="combobox"`, `aria-autocomplete="list"`, `aria-expanded="false"`,
			`aria-controls="collective-suggestions"`, `autocomplete="off"`, ` required`,
		} {
			if !strings.Contains(tag, want) {
				t.Errorf("collective_name input %s lacks %q", tag, want)
			}
		}
		if !strings.Contains(body, `<div id="collective-suggestions-box"></div>`) {
			t.Error("the suggestions box is not an empty div")
		}
		// The input keeps its hint and error references.
		if !strings.Contains(tag, `aria-describedby="collective-name-hint`) {
			t.Errorf("collective_name input %s lost its hint", tag)
		}
	})

	t.Run("password component", func(t *testing.T) {
		if !strings.Contains(body, `data-email-input="email"`) {
			t.Error("the password component does not name the email input")
		}
		if strings.Contains(body, "data-email=") {
			t.Error("the signup page passes a fixed email")
		}
		live := regexp.MustCompile(`<p\b[^>]*\saria-live="polite"[^>]*></p>`).FindAllString(body, -1)
		if len(live) != 1 {
			t.Fatalf("%d empty polite live regions, want 1 (the confirmation message):\n%s", len(live), body)
		}
		if strings.Contains(live[0], " hidden") {
			t.Errorf("the live region %s starts hidden, so a screen reader may not announce it", live[0])
		}
		if strings.Contains(body, "as senhas conferem") || strings.Contains(body, "as senhas não conferem") {
			t.Error("the confirmation message has text before anything is typed")
		}
	})

	t.Run("the role radios start enabled", func(t *testing.T) {
		for _, value := range []string{"owner", "member"} {
			tag := signupInput(t, body, "role", value)
			if regexp.MustCompile(`\sdisabled\b`).MatchString(tag) {
				t.Errorf("role radio %s is disabled in the served HTML", tag)
			}
		}
		if !strings.Contains(body, `id="role-hint"`) {
			t.Error("missing the role hint")
		}
	})

	t.Run("posts without JavaScript", func(t *testing.T) {
		form := regexp.MustCompile(`<form\b[^>]*>`).FindString(body)
		if !strings.Contains(form, `method="post"`) || !strings.Contains(form, `action="/cadastro"`) {
			t.Errorf("form tag = %q, want a post to /cadastro", form)
		}
		for _, name := range []string{
			"name", "email", "phone", "phone_whatsapp", "password", "password_confirm",
			"collective_kind", "collective_name", "collective_id", "role",
		} {
			if len(signupInputs(body, name, "")) == 0 {
				t.Errorf("no input named %q", name)
			}
		}
		if tag := signupInput(t, body, "collective_id", ""); !strings.Contains(tag, `type="hidden"`) || strings.Contains(tag, `x-`) {
			t.Errorf("collective_id = %s, want a plain hidden input", tag)
		}
		for _, name := range []string{"collective_kind", "role"} {
			for _, tag := range signupInputs(body, name, "") {
				if !strings.Contains(tag, " required") {
					t.Errorf("radio %s is not required", tag)
				}
			}
		}
		if !strings.Contains(body, `type="submit"`) {
			t.Error("no submit button")
		}
	})
}

func TestSignupUIScript(t *testing.T) {
	js := signupUIAppJS(t)

	// The password rules are Unicode-aware, like auth.CheckPolicy: the script
	// must use the same character classes, not [a-z] or \d.
	for _, want := range []string{
		"Alpine.data('phoneMask'", "Alpine.data('passwordFields'", "Alpine.data('collectivePicker'",
		`\p{Ll}`, `\p{Lu}`, `\p{Nd}`, `\p{L}`,
		// The new-collective message names the role Administrador (master).
		"quem cria um coletivo novo entra como administrador (master)",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	// A page script may not evaluate strings (the CSP forbids it) or write HTML from user data.
	for _, banned := range []string{"eval(", "new Function", "document.write", "outerHTML"} {
		if strings.Contains(js, banned) {
			t.Errorf("app.js contains %q", banned)
		}
	}
}

func TestSignupSuggestionRedirect(t *testing.T) {
	js := signupUIAppJS(t)
	search := signupPickerMethod(t, js, "search")

	t.Run("search rejects a redirect", func(t *testing.T) {
		// An expired session answers 303 to /entrar; a plain fetch follows it and the login page lands in the
		// suggestions box. The fetch options must carry redirect: 'error' like the event form's refill helper.
		fetch := regexp.MustCompile(`(?s)fetch\(SUGGEST_URL \+ '\?' \+ params, \{.*?\}\)`).FindString(search)
		if fetch == "" {
			t.Fatalf("search() has no fetch of SUGGEST_URL with an options object:\n%s", search)
		}
		if !strings.Contains(fetch, "redirect: 'error'") {
			t.Errorf("search()'s fetch does not reject a redirect:\n%s", fetch)
		}
		for _, want := range []string{"headers: { Accept: 'text/html' },", "signal: controller.signal,"} {
			if !strings.Contains(fetch, want) {
				t.Errorf("search()'s fetch lost %q:\n%s", want, fetch)
			}
		}
	})

	t.Run("a failed search leaves the suggestions untouched", func(t *testing.T) {
		catch := regexp.MustCompile(`(?s)\} catch \{.*?\n          \}`).FindString(search)
		if catch == "" {
			t.Fatalf("search() has no catch for a rejected fetch:\n%s", search)
		}
		if !strings.Contains(catch, "if (controller.signal.aborted) return;") {
			t.Errorf("a failed search no longer ignores an aborted request:\n%s", catch)
		}
		if !strings.Contains(catch, "request = null;") {
			t.Errorf("a failed search leaves a request marked in flight:\n%s", catch)
		}
		// close() empties the box and drops the list. A rejected fetch — a 303 to /entrar or a network failure —
		// keeps what is already there, like refill's failed select: no spinner, no error text, no empty list.
		for _, banned := range []string{"this.close()", "box.", "field-error", "spinner"} {
			if strings.Contains(catch, banned) {
				t.Errorf("a failed search touches the suggestions with %q:\n%s", banned, catch)
			}
		}
	})

	t.Run("refill still rejects a redirect", func(t *testing.T) {
		refill := signupRefill(t, js)
		fetch := regexp.MustCompile(`(?s)fetch\(path \+ '\?' \+ new URLSearchParams\(pairs\), \{.*?\}\)`).FindString(refill)
		if fetch == "" {
			t.Fatalf("refill() has no fetch with an options object:\n%s", refill)
		}
		if !strings.Contains(fetch, "redirect: 'error'") {
			t.Errorf("refill()'s fetch does not reject a redirect:\n%s", fetch)
		}
	})
}

func TestSignupSuggestionsOptionIDs(t *testing.T) {
	app := newTestApp(t)
	collectives := []domain.Collective{
		{ID: "id-alfa", Name: "Baile Alfa"},
		{ID: "id-beta", Name: "<b>Beta</b> & Cia"},
		{ID: "id-gama", Name: "Gama"},
	}
	body := renderPartial(t, app, "signup-suggestions", collectives)

	if !strings.Contains(body, `<ul id="collective-suggestions" class="suggestions" role="listbox">`) {
		t.Errorf("missing the listbox in:\n%s", body)
	}
	for i, c := range collectives {
		id := "collective-suggestion-" + string(rune('0'+i))
		item := regexp.MustCompile(`<li\b[^>]*\bid="` + id + `"[^>]*>`).FindString(body)
		if item == "" {
			t.Errorf("no <li id=%q> in:\n%s", id, body)
			continue
		}
		for _, want := range []string{`role="option"`, `class="suggestions__item"`} {
			if !strings.Contains(item, want) {
				t.Errorf("%s lacks %q", item, want)
			}
		}
		if !strings.Contains(body, `data-collective-id="`+c.ID+`"`) {
			t.Errorf("no data-collective-id=%q in:\n%s", c.ID, body)
		}
	}
	if got := strings.Count(body, `role="option"`); got != len(collectives) {
		t.Errorf("%d options, want %d", got, len(collectives))
	}
	if got := strings.Count(body, "data-collective-id="); got != len(collectives) {
		t.Errorf("%d data-collective-id, want %d", got, len(collectives))
	}
	// The button is not a tab stop: focus stays in the input, which points at the option with aria-activedescendant.
	for _, btn := range regexp.MustCompile(`<button\b[^>]*>`).FindAllString(body, -1) {
		if !strings.Contains(btn, `type="button"`) || !strings.Contains(btn, `tabindex="-1"`) {
			t.Errorf("%s is not a type=button, tabindex=-1 button", btn)
		}
	}
	if !strings.Contains(body, `data-collective-name="&lt;b&gt;Beta&lt;/b&gt; &amp; Cia"`) || strings.Contains(body, "<b>") {
		t.Errorf("a name was not escaped in:\n%s", body)
	}
	if v := cspViolations(body); len(v) > 0 {
		t.Errorf("%s in:\n%s", strings.Join(v, "; "), body)
	}

	for name, empty := range map[string][]domain.Collective{"nil": nil, "empty": {}} {
		if got := strings.TrimSpace(renderPartial(t, app, "signup-suggestions", empty)); got != "" {
			t.Errorf("%s list renders %q, want nothing", name, got)
		}
	}
}

func TestPasswordFieldsOptionalKeys(t *testing.T) {
	app := newTestApp(t)
	call := func(extra map[string]any) string {
		data := map[string]any{
			"Errors":       domain.FieldErrors(nil),
			"Checklist":    passwordChecklist(true),
			"Autocomplete": "new-password",
		}
		for k, v := range extra {
			data[k] = v
		}
		return renderPartial(t, app, "password-fields", data)
	}

	t.Run("only the original keys", func(t *testing.T) {
		body := call(nil)
		if strings.Contains(body, "no value") || strings.Contains(body, "data-email") {
			t.Errorf("an absent optional key leaks into:\n%s", body)
		}
		for _, want := range []string{
			`x-data="passwordFields"`, `id="password"`, `id="password_confirm"`, `id="password-checklist"`, `aria-live="polite"`,
			`<li class="checklist__item" data-rule="history">`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("missing %q in:\n%s", want, body)
			}
		}
		if v := cspViolations(body); len(v) > 0 {
			t.Errorf("%s in:\n%s", strings.Join(v, "; "), body)
		}
	})

	t.Run("EmailInput names an input to read live", func(t *testing.T) {
		body := call(map[string]any{"EmailInput": "email"})
		if !strings.Contains(body, `data-email-input="email"`) || strings.Contains(body, "data-email=") {
			t.Errorf("want data-email-input only in:\n%s", body)
		}
	})

	t.Run("Email is a fixed address, escaped", func(t *testing.T) {
		body := call(map[string]any{"Email": `a"b@example.com`})
		if !strings.Contains(body, `data-email="a&#34;b@example.com"`) || strings.Contains(body, "data-email-input") {
			t.Errorf("want an escaped data-email only in:\n%s", body)
		}
	})
}

// The sign-up page holds both legal documents in full, in a scroll region, and the acceptance box comes
// after them. The termsAccept component (app.js) unlocks the box once the region is read to its end;
// the server HTML never disables it, so the form works without JavaScript.
func TestSignupPageHoldsBothDocumentsBeforeTheAcceptance(t *testing.T) {
	body := signupUIBody(t)
	main := body[strings.Index(body, `<main`):strings.Index(body, `</main>`)]

	// A distinctive sentence of each document (no quote or apostrophe, which html/template escapes).
	const termsSentence = "fica escolhido o foro da comarca de Fortaleza, no Ceará."
	const privacySentence = "O único cookie da Agenda Clubber é o que mantém você conectado."
	for _, s := range []string{termsSentence, privacySentence} {
		if got := strings.Count(main, s); got != 1 {
			t.Errorf("the page holds %q %d times, want 1", s, got)
		}
	}

	region := strings.Index(main, `role="region"`)
	termsTitle := strings.Index(main, `<h2 class="legal__doc">Termos de Uso</h2>`)
	terms := strings.Index(main, termsSentence)
	privacyTitle := strings.Index(main, `<h2 class="legal__doc">Aviso de Privacidade</h2>`)
	privacy := strings.Index(main, privacySentence)
	box := strings.Index(main, `name="aceite"`)
	submit := strings.Index(main, `type="submit"`)
	order := []struct {
		what string
		at   int
	}{{"region", region}, {"Termos de Uso title", termsTitle}, {"Termos de Uso text", terms},
		{"Aviso de Privacidade title", privacyTitle}, {"Aviso de Privacidade text", privacy},
		{"acceptance box", box}, {"submit button", submit}}
	for i, o := range order {
		if o.at < 0 {
			t.Fatalf("the page has no %s", o.what)
		}
		if i > 0 && o.at <= order[i-1].at {
			t.Errorf("%s must come after %s in the document", o.what, order[i-1].what)
		}
	}

	wantAll(t, "scroll region", main,
		`tabindex="0" role="region" aria-label="Termos de Uso e Aviso de Privacidade"`,
		`x-data="termsAccept"`)
}

func TestSignupAcceptanceBoxIsEnabledInTheServerHTML(t *testing.T) {
	main := signupUIBody(t)
	box := regexp.MustCompile(`<input[^>]*name="aceite"[^>]*>`).FindString(main)
	if box == "" {
		t.Fatal("the page has no acceptance checkbox")
	}
	if regexp.MustCompile(`\sdisabled[\s=>]`).MatchString(box) {
		t.Errorf("the server must not disable the box (the form works without JavaScript): %s", box)
	}
	wantAll(t, "acceptance box", box, ` required`, `value="1"`, `aria-describedby="aceite-hint`, `:disabled="locked"`)
	if strings.Contains(box, " checked") {
		t.Errorf("a fresh form must not come back with the box checked: %s", box)
	}
	hint := regexp.MustCompile(`(?s)<p[^>]*id="aceite-hint"[^>]*>(.*?)</p>`).FindStringSubmatch(main)
	if hint == nil {
		t.Fatal("the page has no hint with id aceite-hint")
	}
	if !strings.Contains(hint[1], "role o texto até o fim para liberar a caixa") {
		t.Errorf("hint = %q", hint[1])
	}
	if !strings.Contains(hint[0], ` hidden`) || !strings.Contains(hint[0], `:hidden="unlocked"`) {
		t.Errorf("the hint is hidden in the server HTML (it makes no sense without the script) and shown by the component: %s", hint[0])
	}
	wantAll(t, "label", main,
		`tenho 18 anos ou mais e li e aceito os <a href="/termos" target="_blank" rel="noopener noreferrer">Termos de Uso</a> e o <a href="/privacidade" target="_blank" rel="noopener noreferrer">Aviso de Privacidade</a>`)
}

func TestSignupAcceptanceErrorComesAfterTheBox(t *testing.T) {
	rec := post(signupApp(t, stubStore{}).Router(), "/cadastro", "name=Ana")
	body := rec.Body.String()
	box := strings.Index(body, `name="aceite"`)
	errAt := strings.Index(body, `id="erro-aceite"`)
	if box < 0 || errAt < box {
		t.Errorf("the aceite field error (at %d) must come after the box (at %d)", errAt, box)
	}
	if got := regexp.MustCompile(`<input[^>]*name="aceite"[^>]*>`).FindString(body); strings.Contains(got, " checked") {
		t.Errorf("a form that comes back with errors shows the box unchecked: %s", got)
	}
}

func TestTermsAcceptComponent(t *testing.T) {
	js := signupUIAppJS(t)
	comp := regexp.MustCompile(`(?s)Alpine\.data\('termsAccept'.*?\n    \}\);`).FindString(js)
	if comp == "" {
		t.Fatal("app.js has no termsAccept component (Alpine.data('termsAccept', ...) closed at 4 spaces)")
	}
	for _, want := range []string{"locked", "unlocked", "check()", "this.$root"} {
		if !strings.Contains(comp, want) {
			t.Errorf("termsAccept does not mention %q", want)
		}
	}
	if strings.Contains(comp, ".style.") || strings.Contains(comp, "setAttribute('style'") {
		t.Errorf("termsAccept changes state through inline styles; use properties or classes")
	}
}
