package web

import "github.com/gin-gonic/gin"

// clientKey is the part of a per-IP limiter key that names the client.
func clientKey(c *gin.Context) string {
	return c.ClientIP()
}
