package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/manifest"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/session"
)

var stateRe = regexp.MustCompile(`^[A-Za-z0-9_-]{22,128}$`)

// RegisterAppLogin adds the login broker's routes (spec D11): the public
// JWKS, and POST /api/v1/app-login, which hands a signed token for one app
// to the /app-login page. The page posts it to the app's callback in a form,
// so the token never travels in a URL.
func RegisterAppLogin(srv *Server, svc *session.Service, b ports.LoginBroker) {
	s := srv.s
	srv.GET("/.well-known/jwks.json", func(c *gin.Context) {
		c.Header("Cache-Control", "public, max-age=300")
		c.Data(http.StatusOK, "application/json", b.JWKS())
	})
	srv.API.POST("/app-login", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10))
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			abort(c, http.StatusRequestEntityTooLarge, "TOO_LARGE", "the request is too large")
			return
		}
		var in struct{ App, State, Return string }
		if err != nil || json.Unmarshal(raw, &in) != nil {
			abort(c, http.StatusBadRequest, "INVALID_REQUEST", "expected {app, state, return}")
			return
		}
		parts := strings.Split(in.App, "/")
		if len(parts) != 3 || slices.Contains(parts, "") {
			abort(c, http.StatusBadRequest, "INVALID_REQUEST", "app must be <cluster>/<namespace>/<app>")
			return
		}
		if !stateRe.MatchString(in.State) {
			abort(c, http.StatusBadRequest, "INVALID_STATE", "the app's login state is missing or malformed; open the app again")
			return
		}
		if len(in.Return) > 2<<10 {
			abort(c, http.StatusBadRequest, "INVALID_REQUEST", "return is too long")
			return
		}
		cl, ok := s.d.Config.Cluster(parts[0])
		if !ok {
			abort(c, http.StatusNotFound, "NOT_FOUND", "unknown app")
			return
		}
		app, auth, err := svc.AppAccess(c.Request.Context(), in.App)
		if err != nil {
			abortErr(c, err)
			return
		}
		caller := CallerFrom(c)
		if !allowed(auth, caller) && !s.allowNamespaceUser(c, auth, app) {
			return
		}
		tok, _, err := b.Issue(caller, in.App, in.State, s.now())
		if err != nil {
			abortErr(c, err)
			return
		}
		s.d.Log.Info("app login", "app", in.App, "user", caller.Username)
		c.JSON(http.StatusOK, gin.H{
			"action": "https://" + cl.AppHost(app.Name, app.Namespace) + "/_rcs/auth/callback",
			"fields": gin.H{"token": tok, "state": in.State, "return": in.Return},
		})
	})
}

// allowed: the app's lists, when set, decide (spec D11); with none, the
// caller passes only through namespace access.
func allowed(a manifest.Auth, c ports.Caller) bool {
	if len(a.AllowedUsers)+len(a.AllowedGroups) == 0 {
		return false
	}
	if slices.Contains(a.AllowedUsers, c.Username) {
		return true
	}
	for _, g := range c.Groups {
		if slices.Contains(a.AllowedGroups, g) {
			return true
		}
	}
	return false
}

// allowNamespaceUser decides for a caller who is not on the app's allow
// lists: an app without allow lists is open to whoever can use its namespace.
// When it refuses, it has already answered the request.
func (s *server) allowNamespaceUser(c *gin.Context, auth manifest.Auth, app ports.App) bool {
	if len(auth.AllowedUsers)+len(auth.AllowedGroups) > 0 {
		abort(c, http.StatusForbidden, "NOT_ALLOWED", "you are not allowed to use this app")
		return false
	}
	if err := s.checkNamespace(c, app.Cluster, app.Namespace); err != nil {
		// Only a refusal means "not allowed"; an outage or an expired
		// token is reported as what it is.
		if cappbackend.IsForbidden(err) || cappbackend.IsNotFound(err) {
			abort(c, http.StatusForbidden, "NOT_ALLOWED", "you are not allowed to use this app")
		} else {
			abortErr(c, err)
		}
		return false
	}
	return true
}
