package web

import (
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The two public legal pages, GET /privacidade and GET /termos. Each body is one
// partial (legal-privacidade, legal-termos), so the sign-up form can include the
// same text; the tests read the page the way a person without JavaScript does.

// legalPages lists the pages with what each must hold: its title, sentences that
// belong to it alone (none has a quote or an apostrophe, which html/template
// escapes), and the table captions.
var legalPages = []struct {
	path, title, partial string
	sentences            []string
	tables               []string
}{
	{
		path: "/privacidade", title: "Aviso de Privacidade", partial: "legal-privacidade",
		sentences: []string{
			"Última atualização: 1º de dezembro de 2026",
			"Razão social: 61.562.425 JOAO PEDRO PEIXOTO DE MAGALHAES",
			"CNPJ: 61.562.425/0001-89",
			"O único cookie da Agenda Clubber é o que mantém você conectado.",
			"A Agenda Clubber é só para maiores de 18 anos.",
			"Dúvidas sobre este aviso:",
		},
		tables: []string{
			"Para que usamos os dados e a base legal de cada uso",
			"Por quanto tempo guardamos cada dado",
		},
	},
	{
		path: "/termos", title: "Termos de Uso", partial: "legal-termos",
		sentences: []string{
			"Última atualização: 1º de dezembro de 2026",
			"Razão social: 61.562.425 JOAO PEDRO PEIXOTO DE MAGALHAES",
			"CNPJ: 61.562.425/0001-89",
			"fica escolhido o foro da comarca de Fortaleza, no Ceará.",
			"Dúvidas, denúncias e pedidos sobre estes termos ou sobre a sua conta:",
		},
		tables: []string{"Papéis, quem são e o que podem fazer"},
	},
}

// footerLinks are the two links every page's footer carries.
var footerLinks = []string{`<a href="/privacidade">privacidade</a>`, `<a href="/termos">termos</a>`}

func TestLegalPagesArePublic(t *testing.T) {
	r := newTestApp(t).Router()
	for _, p := range legalPages {
		t.Run(p.path, func(t *testing.T) {
			rec := do(r, http.MethodGet, p.path, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			checkSecurityHeaders(t, rec.Header())
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Errorf("Content-Type = %q, want text/html", ct)
			}
			body := rec.Body.String()
			wantAll(t, p.path, body,
				"<title>"+p.title+" · AGENDA CLUBBER</title>",
				`<h1 class="panel__title">`+p.title+`</h1>`)
			if v := cspViolations(body); len(v) > 0 {
				t.Errorf("%s", strings.Join(v, "; "))
			}
		})
	}
}

func TestLegalPagesHoldTheWholeText(t *testing.T) {
	r := newTestApp(t).Router()
	for _, p := range legalPages {
		t.Run(p.path, func(t *testing.T) {
			body := do(r, http.MethodGet, p.path, nil).Body.String()
			wantAll(t, p.path, body, p.sentences...)
			if got := strings.Count(body, "<table"); got != len(p.tables) {
				t.Errorf("%d tables, want %d", got, len(p.tables))
			}
			for _, caption := range p.tables {
				wantAll(t, p.path, body, `aria-label="`+caption+`"`)
			}
			if got, want := strings.Count(body, `<th scope="col">`), len(regexp.MustCompile(`<th[ >]`).FindAllString(body, -1)); got != want {
				t.Errorf("%d of %d header cells have scope=col", got, want)
			}
			wantAll(t, p.path, body, `<a href="mailto:ignisdev@magalz.space">`)
		})
	}
}

func TestLegalPagesDoNotAcceptOtherWaysIn(t *testing.T) {
	r := newTestApp(t).Router()
	for _, p := range legalPages {
		t.Run(p.path, func(t *testing.T) {
			if rec := do(r, http.MethodGet, p.path+"/", nil); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s/ = %d, want 404", p.path, rec.Code)
			}
			// HEAD and the unknown methods answer as any other public page does.
			for _, m := range []string{http.MethodHead, http.MethodOptions, http.MethodPut} {
				want := do(r, m, "/entrar", nil, withOrigin).Code
				if got := do(r, m, p.path, nil, withOrigin).Code; got != want {
					t.Errorf("%s %s = %d, want %d like /entrar", m, p.path, got, want)
				}
			}
			if rec := do(r, http.MethodDelete, p.path, nil, withOrigin); rec.Code != http.StatusNotFound {
				t.Errorf("DELETE %s = %d, want the 404 of any public page", p.path, rec.Code)
			}
			if rec := post(r, p.path, ""); rec.Code != http.StatusNotFound {
				t.Errorf("POST %s = %d, want 404 (the pages are read only)", p.path, rec.Code)
			}
		})
	}
}

func TestLegalPagesAreOpenToASignedInPerson(t *testing.T) {
	e := newLoginEnv(t)
	cookie := loginAs(t, e.app, e.user(t))
	for _, p := range legalPages {
		rec := do(e.r, http.MethodGet, p.path, nil, withCookie(cookie))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s signed in = %d, want 200", p.path, rec.Code)
			continue
		}
		wantAll(t, p.path, rec.Body.String(), p.sentences...)
	}
}

func TestFooterLinksToTheLegalPages(t *testing.T) {
	e := newLoginEnv(t)
	cookie := loginAs(t, e.app, e.user(t))
	pages := []struct {
		what, path string
		mod        []func(*http.Request)
	}{
		{"login page", "/entrar", nil},
		{"sign-up page", "/cadastro", nil},
		{"privacy page", "/privacidade", nil},
		{"terms page", "/termos", nil},
		{"calendar page", "/", []func(*http.Request){withCookie(cookie)}},
	}
	for _, p := range pages {
		rec := do(e.r, http.MethodGet, p.path, nil, p.mod...)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", p.path, rec.Code)
			continue
		}
		wantAll(t, p.what, rec.Body.String(), footerLinks...)
	}
}

func TestLoginAndSignupPagesLinkBothDocuments(t *testing.T) {
	r := newTestApp(t).Router()
	for _, path := range []string{"/entrar", "/cadastro"} {
		body := do(r, http.MethodGet, path, nil).Body.String()
		main := body[strings.Index(body, `<main`):strings.Index(body, `</main>`)]
		for _, link := range []string{`<a href="/privacidade"`, `<a href="/termos"`} {
			wantAll(t, path+" main", main, link)
		}
	}
}

var legalBadMarkup = regexp.MustCompile(`(?i)\sstyle\s*=|\son[a-z]+\s*=|<script`)

func TestLegalPartialsHaveNoInlineStyleOrHandlers(t *testing.T) {
	for _, p := range legalPages {
		src, err := os.ReadFile("../../web/templates/partials/" + p.partial + ".html")
		if err != nil {
			t.Fatal(err)
		}
		if m := legalBadMarkup.FindString(string(src)); m != "" {
			t.Errorf("%s holds %q; the CSP forbids inline style, handlers and scripts", p.partial, m)
		}
		if strings.Contains(string(src), "template.HTML") {
			t.Errorf("%s uses template.HTML", p.partial)
		}
	}
}

func TestLegalPagesLinkTheRegulatorSafely(t *testing.T) {
	r := newTestApp(t).Router()
	body := do(r, http.MethodGet, "/privacidade", nil).Body.String()
	links := regexp.MustCompile(`<a [^>]*href="(https?://[^"]+)"[^>]*>`).FindAllStringSubmatch(body, -1)
	external := 0
	for _, m := range links {
		u, err := url.Parse(m[1])
		if err != nil || u.Host == "agendaclubber.magalz.space" {
			continue // the site's own address links to "/"
		}
		external++
		wantAll(t, m[1], m[0], `rel="noopener noreferrer nofollow"`, `target="_blank"`)
	}
	if external == 0 {
		t.Error("no external link found; the ANPD link should be one")
	}
}
