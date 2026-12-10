package api

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/ports"
)

const (
	callerKey       = "studio.caller"
	identityTTL     = 60 * time.Second
	namespaceTTL    = 30 * time.Second
	maxCacheEntries = 10000
)

// ttlCache maps a key to a value until it expires. When full it is emptied:
// a cache miss only costs one capp-backend call.
type ttlCache[V any] struct {
	mu      sync.Mutex
	ttl     time.Duration
	entries map[[32]byte]ttlEntry[V]
}

type ttlEntry[V any] struct {
	v   V
	exp time.Time
}

func newCache[V any](ttl time.Duration) *ttlCache[V] {
	return &ttlCache[V]{ttl: ttl, entries: map[[32]byte]ttlEntry[V]{}}
}

func (c *ttlCache[V]) get(k [32]byte, now time.Time) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[k]
	if !ok || now.After(e.exp) {
		var zero V
		return zero, false
	}
	return e.v, true
}

func (c *ttlCache[V]) put(k [32]byte, v V, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= maxCacheEntries {
		clear(c.entries)
	}
	c.entries[k] = ttlEntry[V]{v: v, exp: now.Add(c.ttl)}
}

func key(parts ...string) [32]byte { return sha256.Sum256([]byte(strings.Join(parts, "\x00"))) }

// CallerFrom returns the caller the Identity middleware verified.
func CallerFrom(c *gin.Context) ports.Caller {
	v, _ := c.Get(callerKey)
	caller, _ := v.(ports.Caller)
	return caller
}

// identity requires a capp-backend bearer token and resolves it with whoami.
func (s *server) identity() gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		if !ok || strings.TrimSpace(token) == "" {
			abort(c, http.StatusUnauthorized, "UNAUTHORIZED", "a capp-backend bearer token is required")
			return
		}
		k := key(token)
		caller, hit := s.identities.get(k, s.now())
		if !hit {
			who, err := s.d.Backend.WhoAmI(c.Request.Context(), token)
			switch {
			case errors.Is(err, cappbackend.ErrIdentityUnsupported):
				abort(c, http.StatusServiceUnavailable, "IDENTITY_UNSUPPORTED", err.Error())
				return
			case err != nil:
				abortErr(c, err)
				return
			}
			caller = ports.Caller{Token: token, Username: who.Username, Groups: who.Groups}
			s.identities.put(k, caller, s.now())
		}
		c.Set(callerKey, caller)
		c.Next()
	}
}

// knownCluster answers 404 for a cluster studio is not configured for.
func (s *server) knownCluster() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, ok := s.d.Config.Cluster(c.Param("cluster")); !ok {
			abort(c, http.StatusNotFound, "NOT_FOUND", "unknown cluster "+c.Param("cluster"))
			return
		}
		c.Next()
	}
}

// namespaceAccess lets a request through only when capp-backend lets the
// caller read the namespace. Store data is never served on its own authority.
func (s *server) namespaceAccess() gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := s.checkNamespace(c, c.Param("cluster"), c.Param("namespace")); err != nil {
			abortErr(c, err)
			return
		}
		c.Next()
	}
}

// checkNamespace asks capp-backend, as the caller, for the namespace.
func (s *server) checkNamespace(c *gin.Context, cluster, ns string) error {
	caller := CallerFrom(c)
	k := key(caller.Token, cluster, ns)
	if _, ok := s.namespaces.get(k, s.now()); ok {
		return nil
	}
	if _, err := s.d.Backend.GetNamespace(c.Request.Context(), caller, cluster, ns); err != nil {
		return err
	}
	s.namespaces.put(k, struct{}{}, s.now())
	return nil
}

// editAccess lets a request through only when the caller can change the
// namespace, before studio writes anything with its own credentials (git,
// the Store). The probe is listing Secret names: every studio feature writes
// Secrets as the user (workspace, runtime, credentials), and Kubernetes'
// view role cannot list them.
func (s *server) editAccess() gin.HandlerFunc {
	return func(c *gin.Context) {
		caller, cluster, ns := CallerFrom(c), c.Param("cluster"), c.Param("namespace")
		k := key(caller.Token, cluster, ns)
		if _, ok := s.editors.get(k, s.now()); !ok {
			if _, err := s.d.Backend.SecretNames(c.Request.Context(), caller, cluster, ns); err != nil {
				if cappbackend.IsForbidden(err) {
					abort(c, http.StatusForbidden, "EDIT_FORBIDDEN", "you can read namespace "+ns+" but not change it; studio needs edit rights there")
					return
				}
				abortErr(c, err)
				return
			}
			s.editors.put(k, struct{}{}, s.now())
		}
		c.Next()
	}
}
