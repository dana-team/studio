package api

import (
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/session"
)

type appJSON struct {
	ID              string    `json:"id"`
	Cluster         string    `json:"cluster"`
	Namespace       string    `json:"namespace"`
	Name            string    `json:"name"`
	CloneURL        string    `json:"cloneUrl"`
	WebURL          string    `json:"webUrl"`
	Template        string    `json:"template"`
	TemplateVersion string    `json:"templateVersion"`
	CreatedBy       string    `json:"createdBy"`
	CreatedAt       time.Time `json:"createdAt"`
	Functions       []string  `json:"functions"`
	// AppURL is where the published app is served (clusters[].appHostname).
	AppURL string `json:"appUrl"`
}

func (s *server) toAppJSON(a ports.App) appJSON {
	fns := a.Functions
	if fns == nil {
		fns = []string{}
	}
	url := ""
	if cl, ok := s.d.Config.Cluster(a.Cluster); ok {
		url = "https://" + cl.AppHost(a.Name, a.Namespace)
	}
	return appJSON{a.ID, a.Cluster, a.Namespace, a.Name, a.CloneURL, a.WebURL, a.Template, a.TemplateVersion, a.CreatedBy, a.CreatedAt, fns, url}
}

// sessionJSON leaves out the workspace token: only studio uses it.
type sessionJSON struct {
	ID           string    `json:"id"`
	AppID        string    `json:"appId"`
	Owner        string    `json:"owner"`
	Status       string    `json:"status"`
	WorkspaceURL string    `json:"workspaceUrl"`
	DraftHead    string    `json:"draftHead"`
	CreatedAt    time.Time `json:"createdAt"`
	LastSeen     time.Time `json:"lastSeen"`
}

func toSessionJSON(s ports.Session) sessionJSON {
	return sessionJSON{s.ID, s.AppID, s.Owner, s.Status, s.WorkspaceURL, s.DraftHead, s.CreatedAt, s.LastSeen}
}

func appID(c *gin.Context) string {
	return ports.RepoRef{Cluster: c.Param("cluster"), Namespace: c.Param("namespace"), App: c.Param("app")}.ID()
}

// RegisterApps adds the app routes under the namespace group.
func RegisterApps(srv *Server, svc *session.Service) {
	g := srv.Namespace
	g.GET("/apps", func(c *gin.Context) {
		apps, err := svc.ListApps(c.Request.Context(), CallerFrom(c), c.Param("cluster"), c.Param("namespace"))
		if err != nil {
			abortErr(c, err)
			return
		}
		items := make([]appJSON, 0, len(apps))
		for _, a := range apps {
			items = append(items, srv.s.toAppJSON(a))
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	g.POST("/apps", srv.s.editAccess(), func(c *gin.Context) {
		var body struct {
			Name string `json:"name"`
		}
		if !bindJSON(c, &body, maxSmallBody, "send {\"name\": \"<app name>\"}") {
			return
		}
		a, warnings, err := svc.CreateApp(c.Request.Context(), CallerFrom(c), c.Param("cluster"), c.Param("namespace"), body.Name)
		if err != nil {
			abortErr(c, err)
			return
		}
		if warnings == nil {
			warnings = []string{}
		}
		c.JSON(http.StatusCreated, gin.H{"app": srv.s.toAppJSON(a), "warnings": warnings})
	})
	g.GET("/apps/:app", func(c *gin.Context) {
		a, err := svc.GetApp(c.Request.Context(), CallerFrom(c), appID(c))
		if err != nil {
			abortErr(c, err)
			return
		}
		c.JSON(http.StatusOK, srv.s.toAppJSON(a))
	})
	g.POST("/apps/:app/sessions", srv.s.editAccess(), func(c *gin.Context) {
		// The body is not used, but net/http notices that the client is gone,
		// and cancels the start, only once it has been read.
		_, _ = io.Copy(io.Discard, http.MaxBytesReader(c.Writer, c.Request.Body, maxSmallBody))
		s, reattached, err := svc.StartSession(c.Request.Context(), CallerFrom(c), appID(c))
		if err != nil {
			abortErr(c, err)
			return
		}
		status := http.StatusCreated
		if reattached {
			status = http.StatusOK
		}
		c.JSON(status, toSessionJSON(s))
	})
}
