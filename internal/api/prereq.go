package api

import (
	"context"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/prereq"
)

// Prerequisites is what the prerequisite routes need (prereq.Checker).
type Prerequisites interface {
	Check(ctx context.Context, caller ports.Caller, cluster, ns string) ([]prereq.Item, error)
	Fix(ctx context.Context, caller ports.Caller, cluster, ns string) ([]prereq.Item, error)
}

// RegisterPrereq adds GET …/prerequisites and POST …/prerequisites/fix.
func RegisterPrereq(s *Server, p Prerequisites) {
	run := func(f func(context.Context, ports.Caller, string, string) ([]prereq.Item, error)) gin.HandlerFunc {
		return func(c *gin.Context) {
			items, err := f(c.Request.Context(), CallerFrom(c), c.Param("cluster"), c.Param("namespace"))
			if err != nil {
				abortErr(c, err)
				return
			}
			c.JSON(200, gin.H{"items": items})
		}
	}
	s.Namespace.GET("/prerequisites", run(p.Check))
	s.Namespace.POST("/prerequisites/fix", run(p.Fix))
}
