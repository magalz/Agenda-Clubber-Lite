package web

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// legalRoutes registers the legal pages, open to anyone: GET /privacidade (the
// Aviso de Privacidade) and GET /termos (the Termos de Uso). Each body is one
// static partial (legal-privacidade, legal-termos), so the sign-up form can show
// the same text.
func (a *App) legalRoutes(public, authed *gin.RouterGroup) {
	public.GET("/privacidade", a.privacyPage)
}

func (a *App) privacyPage(c *gin.Context) {
	a.page(c, http.StatusOK, "auth/privacidade", PageData{Title: "Aviso de Privacidade"})
}
