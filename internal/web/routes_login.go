package web

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"

	"github.com/magalz/agenda-clubber-lite/internal/accounts"
)

// loginRoutes registers login and logout (/entrar, /sair).
// public needs no session; authed requires one (see Router).
func (a *App) loginRoutes(public, authed *gin.RouterGroup) {
	public.GET("/entrar", a.loginForm)
	public.POST("/entrar", a.loginSubmit)
	authed.POST("/sair", a.logout)
}

// loginView is the data of pages/auth/entrar.html.
type loginView struct {
	Next    string // where to go after the login, already through safeNext
	Message string // the one status line, or "" for none
	Resend  bool   // offer to send the confirmation e-mail again
	Contact bool   // the message ends with the contact address as a link
}

// loginMsgRejected is the answer to a wrong password and to a blocked client
// alike, so the block never tells which addresses have an account. The block
// lasts until 15 minutes after the first wrong password, hence "até".
const loginMsgRejected = "e-mail ou senha incorretos. depois de 5 tentativas erradas, esta conexão espera até 15 minutos."

// loginFailure is what the login page says for one outcome of accounts.Login.
// The messages never say more than the outcome: only the right password gets
// as far as the state of the account.
type loginFailure struct {
	err     error
	message string
	resend  bool
	contact bool
}

// loginFailed is the answer to a wrong password and to a blocked client.
var loginFailed = loginFailure{err: accounts.ErrLoginFailed, message: loginMsgRejected}

var loginFailures = []loginFailure{
	loginFailed,
	{err: accounts.ErrLoginPendingEmail, message: "confirme seu e-mail antes de entrar.", resend: true},
	{err: accounts.ErrLoginPendingApproval, message: "seu cadastro aguarda a aprovação do admin. você recebe um e-mail quando for aprovado."},
	{err: accounts.ErrLoginDisabled, message: "esta conta está desativada. fale com", contact: true},
}

// loginForm shows the form, or sends a signed-in user on.
func (a *App) loginForm(c *gin.Context) {
	next := safeNext(c.Query("next"))
	if _, ok := a.currentUser(c); ok {
		a.redirect(c, next)
		return
	}
	a.page(c, http.StatusOK, "auth/entrar", PageData{Title: "Entrar", Data: loginView{Next: next}})
}

// loginSubmit checks the credentials and starts the session. The rate limit
// comes first, before the body is read or the store is touched; the page it
// answers with cannot know where the person was going, so it sends them to the
// calendar.
func (a *App) loginSubmit(c *gin.Context) {
	if !a.Limits.Login.Allow("login:"+clientKey(c), a.Now()) {
		a.page(c, http.StatusTooManyRequests, "auth/entrar", PageData{Title: "Entrar", Data: loginView{Next: "/", Message: msgTooMany}})
		return
	}
	form, err := a.parseForm(c)
	if err != nil {
		c.String(http.StatusBadRequest, "requisição inválida")
		return
	}
	next := safeNext(form.Get("next"))

	// A blocked client gets the failed-login answer without any password check,
	// so the block says nothing about which e-mails are registered.
	if a.passwordBlocked(c) {
		a.loginRejected(c, form.Get("email"), next, loginFailed)
		return
	}

	user, err := accounts.Login(c.Request.Context(), a.Store, form.Get("email"), form.Get("password"))
	if err == nil {
		if err := a.signIn(c, user.ID); err != nil {
			a.Log.Error("login: start session", "user", user.ID, "err", err)
			c.String(http.StatusInternalServerError, "erro interno")
			return
		}
		a.redirect(c, next)
		return
	}
	for _, f := range loginFailures {
		if errors.Is(err, f.err) {
			if errors.Is(err, accounts.ErrLoginFailed) {
				a.chargePasswordFailure(c)
			}
			a.loginRejected(c, form.Get("email"), next, f)
			return
		}
	}
	// accounts.Login keeps the e-mail and the password out of its errors.
	a.Log.Error("login", "err", err)
	c.String(http.StatusInternalServerError, "erro interno")
}

// loginRejected answers 401 with the login form and the status of f. Only the
// e-mail goes back into the form, never the password.
func (a *App) loginRejected(c *gin.Context, email, next string, f loginFailure) {
	a.page(c, http.StatusUnauthorized, "auth/entrar", PageData{
		Title: "Entrar",
		Form:  url.Values{"email": {email}},
		Data:  loginView{Next: next, Message: f.message, Resend: f.resend, Contact: f.contact},
	})
}

// passwordFailureKey is the key of the client's wrong passwords in
// Limits.PasswordFailures, shared by the login, the password change and the email change.
func passwordFailureKey(c *gin.Context) string { return "pwfail:" + clientKey(c) }

// passwordBlocked reports whether the client has given five wrong passwords in
// the last 15 minutes (counted from the first one), on any account.
func (a *App) passwordBlocked(c *gin.Context) bool {
	return a.Limits.PasswordFailures.Blocked(passwordFailureKey(c), a.Now())
}

// chargePasswordFailure counts one wrong password against the client. A success
// never clears the count, and nothing is written to the account (ACL-146).
func (a *App) chargePasswordFailure(c *gin.Context) {
	a.Limits.PasswordFailures.Allow(passwordFailureKey(c), a.Now())
}

// logout ends the session and goes back to the login page.
func (a *App) logout(c *gin.Context) {
	if err := a.signOut(c); err != nil {
		a.Log.Error("logout", "err", err)
		c.String(http.StatusInternalServerError, "erro interno")
		return
	}
	a.redirect(c, "/entrar")
}
