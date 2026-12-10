package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/session"
)

type publishJSON struct {
	ID        string    `json:"id"`
	AppID     string    `json:"appId"`
	Kind      string    `json:"kind"`
	CommitSHA string    `json:"commitSha"`
	Phase     string    `json:"phase"`
	Message   string    `json:"message"`
	StartedBy string    `json:"startedBy"`
	StartedAt time.Time `json:"startedAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func toPublishJSON(p ports.Publish) publishJSON {
	return publishJSON{p.ID, p.AppID, p.Kind, p.CommitSHA, p.Phase, p.Message, p.StartedBy, p.StartedAt, p.UpdatedAt}
}

// RegisterPublish adds the publish routes under the namespace group. GET of
// one publish advances its phase from the build and the Capp.
func RegisterPublish(srv *Server, svc *session.Service) {
	g := srv.Namespace
	start := func(run func(*gin.Context) (ports.Publish, error)) gin.HandlerFunc {
		return func(c *gin.Context) {
			p, err := run(c)
			if err != nil {
				abortErr(c, err)
				return
			}
			c.JSON(http.StatusAccepted, toPublishJSON(p))
		}
	}
	g.POST("/apps/:app/publish", srv.s.editAccess(), start(func(c *gin.Context) (ports.Publish, error) {
		return svc.Publish(c.Request.Context(), CallerFrom(c), appID(c))
	}))
	g.POST("/apps/:app/sync", srv.s.editAccess(), start(func(c *gin.Context) (ports.Publish, error) {
		return svc.Sync(c.Request.Context(), CallerFrom(c), appID(c))
	}))
	g.GET("/apps/:app/publishes", func(c *gin.Context) {
		ps, err := svc.Publishes(c.Request.Context(), CallerFrom(c), appID(c))
		if err != nil {
			abortErr(c, err)
			return
		}
		items := make([]publishJSON, 0, len(ps))
		for _, p := range ps {
			items = append(items, toPublishJSON(p))
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	g.GET("/apps/:app/publishes/:id", func(c *gin.Context) {
		p, err := svc.PublishStatus(c.Request.Context(), CallerFrom(c), appID(c), c.Param("id"))
		if err != nil {
			abortErr(c, err)
			return
		}
		c.JSON(http.StatusOK, toPublishJSON(p))
	})
}
