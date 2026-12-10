package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

const loginBodyLimit = 4 << 10

// RegisterLogin adds the two capp-backend login proxies the web UI uses
// before it has a token: GET /api/v1/auth/mode and POST /api/v1/auth/login.
// They sit outside the identity middleware. The password is passed on and
// never logged; the refresh token is dropped (the user logs in again).
func RegisterLogin(srv *Server) {
	d := srv.s.d
	auth := srv.Engine.Group("/api/v1/auth")
	auth.GET("/mode", func(c *gin.Context) {
		mode, err := d.Backend.AuthMode(c.Request.Context())
		if err != nil {
			abortErr(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"mode": mode})
	})
	auth.POST("/login", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, loginBodyLimit))
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			abort(c, http.StatusRequestEntityTooLarge, "TOO_LARGE", "the login request is too large")
			return
		}
		var in struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err != nil || json.Unmarshal(raw, &in) != nil || in.Username == "" || in.Password == "" {
			abort(c, http.StatusBadRequest, "INVALID_REQUEST", "username and password are required")
			return
		}
		tp, err := d.Backend.PasswordLogin(c.Request.Context(), in.Username, in.Password)
		if err != nil {
			abortErr(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"accessToken": tp.AccessToken, "expiresAt": tp.ExpiresAt})
	})
}
