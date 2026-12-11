// Package api is studio's HTTP API (Gin). Every /api/v1 route needs a
// capp-backend token; namespace routes also need capp-backend to let the
// caller read the namespace.
package api

import (
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/ports"
)

// Deps are the API's collaborators.
type Deps struct {
	Config  *config.Config
	Backend *cappbackend.Client
	Store   ports.Store
	Log     *slog.Logger
	Now     func() time.Time
}

type server struct {
	d          Deps
	identities *ttlCache[ports.Caller]
	namespaces *ttlCache[struct{}]
	editors    *ttlCache[struct{}]
}

func (s *server) now() time.Time { return s.d.Now() }

// Server is the engine plus the route groups later route files attach to.
type Server struct {
	*gin.Engine
	// API is /api/v1, behind identity.
	API *gin.RouterGroup
	// Namespace is /api/v1/clusters/:cluster/namespaces/:namespace, behind
	// identity and namespace access.
	Namespace *gin.RouterGroup

	s         *server
	streams   chan struct{}
	closeOnce sync.Once
	standby   *atomic.Bool
}

// Standby makes this process answer 503 STANDBY to everything but
// /healthz, and closes the event streams. A process that lost the store to
// a newer one (a Knative upgrade) goes on standby instead of exiting: an
// exit restarts the container, and the restarted process would claim the
// store back. Knative stops the old pod once the new revision has the
// traffic.
func (srv *Server) Standby() {
	srv.standby.Store(true)
	srv.CloseStreams()
}

// CloseStreams ends every event stream (clients reconnect with
// Last-Event-ID), so shutdown need not cancel the other requests.
func (srv *Server) CloseStreams() { srv.closeOnce.Do(func() { close(srv.streams) }) }

// NewServer builds the engine with the health, identity and discovery routes.
// GET /api/v1/clusters lists the clusters studio serves, so the console can
// show its Studio section only for those.
func NewServer(d Deps) *Server {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	s := &server{d: d, identities: newCache[ports.Caller](identityTTL), namespaces: newCache[struct{}](namespaceTTL),
		editors: newCache[struct{}](namespaceTTL)}
	standby := new(atomic.Bool)
	e := gin.New()
	e.Use(gin.Recovery(), cors(d.Config.ConsoleOrigins()), s.logErrors(), func(c *gin.Context) {
		if standby.Load() && c.Request.URL.Path != "/healthz" {
			abort(c, http.StatusServiceUnavailable, "STANDBY", "studio is restarting; try again in a moment")
		}
	})
	// Studio serves no UI (the RCS console does): every other path is a 404.
	e.NoRoute(apiNotFound)
	e.GET("/healthz", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	e.GET("/readyz", func(c *gin.Context) {
		if d.Store != nil {
			if err := d.Store.Ping(c.Request.Context()); err != nil {
				c.String(http.StatusServiceUnavailable, "store: "+err.Error())
				return
			}
		}
		c.String(http.StatusOK, "ok")
	})

	v1 := e.Group("/api/v1", s.identity())
	v1.GET("/me", func(c *gin.Context) {
		caller := CallerFrom(c)
		groups := caller.Groups
		if groups == nil {
			groups = []string{}
		}
		c.JSON(http.StatusOK, gin.H{"username": caller.Username, "groups": groups})
	})
	v1.GET("/clusters", func(c *gin.Context) {
		names := make([]string, 0, len(d.Config.Clusters))
		for _, cl := range d.Config.Clusters {
			names = append(names, cl.Name)
		}
		c.JSON(http.StatusOK, gin.H{"items": names})
	})
	cluster := v1.Group("/clusters/:cluster", s.knownCluster())
	cluster.GET("/namespaces", func(c *gin.Context) {
		list, err := d.Backend.ListNamespaces(c.Request.Context(), CallerFrom(c), c.Param("cluster"))
		if err != nil {
			abortErr(c, err)
			return
		}
		c.JSON(http.StatusOK, list)
	})
	ns := cluster.Group("/namespaces/:namespace", s.namespaceAccess())

	return &Server{Engine: e, API: v1, Namespace: ns, s: s, streams: make(chan struct{}), standby: standby}
}

func (s *server) logErrors() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		for _, err := range c.Errors {
			s.d.Log.Error("request failed", "method", c.Request.Method, "path", c.FullPath(), "error", err.Err)
		}
	}
}
