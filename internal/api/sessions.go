package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/session"
)

// sseHeartbeat is how often an idle event stream gets a comment line, so
// proxies keep it open.
var sseHeartbeat = 15 * time.Second

type roundJSON struct {
	N         int        `json:"n"`
	Request   string     `json:"request"`
	Status    string     `json:"status"`
	Summary   string     `json:"summary"`
	CommitSHA string     `json:"commitSha"`
	Reason    string     `json:"reason"`
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt"`
}

// RegisterSessions adds /api/v1/sessions/:id routes. Each answers 404 unless
// the caller owns the session.
func RegisterSessions(srv *Server, svc *session.Service) {
	id := func(c *gin.Context) string { return c.Param("id") }
	// The caller must own the session and still be able to read its app's
	// namespace: a session gives no access its owner has since lost.
	g := srv.API.Group("/sessions/:id", func(c *gin.Context) {
		app, err := svc.SessionApp(c.Request.Context(), CallerFrom(c), id(c))
		if err == nil {
			err = srv.s.checkNamespace(c, app.Cluster, app.Namespace)
		}
		if err != nil {
			abortErr(c, err)
			return
		}
		c.Next()
	})
	g.GET("", func(c *gin.Context) {
		s, err := svc.GetSession(c.Request.Context(), CallerFrom(c), id(c))
		if err != nil {
			abortErr(c, err)
			return
		}
		rounds, err := svc.Rounds(c.Request.Context(), CallerFrom(c), id(c))
		if err != nil {
			abortErr(c, err)
			return
		}
		rs := make([]roundJSON, 0, len(rounds))
		for _, r := range rounds {
			rs = append(rs, roundJSON{r.N, r.Request, r.Status, r.Summary, r.CommitSHA, r.Reason, r.StartedAt, r.EndedAt})
		}
		c.JSON(http.StatusOK, gin.H{"session": toSessionJSON(s), "rounds": rs})
	})
	g.DELETE("", func(c *gin.Context) {
		if err := svc.EndSession(c.Request.Context(), CallerFrom(c), id(c)); err != nil {
			abortErr(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	g.POST("/messages", func(c *gin.Context) {
		var body struct {
			Text string `json:"text"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			abort(c, http.StatusBadRequest, "INVALID_BODY", "send {\"text\": \"<your request>\"}")
			return
		}
		n, err := svc.SendMessage(c.Request.Context(), CallerFrom(c), id(c), body.Text)
		if err != nil {
			abortErr(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"round": n})
	})
	g.POST("/cancel", func(c *gin.Context) {
		if err := svc.Cancel(c.Request.Context(), CallerFrom(c), id(c)); err != nil {
			abortErr(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	g.POST("/heartbeat", func(c *gin.Context) {
		l, err := svc.Heartbeat(c.Request.Context(), CallerFrom(c), id(c))
		if err != nil {
			abortErr(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"expiresAt": l.ExpiresAt})
	})
	g.GET("/files", func(c *gin.Context) {
		paths, err := svc.Files(c.Request.Context(), CallerFrom(c), id(c))
		if err != nil {
			abortErr(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": paths})
	})
	g.GET("/files/*path", func(c *gin.Context) {
		b, err := svc.File(c.Request.Context(), CallerFrom(c), id(c), strings.TrimPrefix(c.Param("path"), "/"))
		if err != nil {
			abortErr(c, err)
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "application/octet-stream", b)
	})
	g.POST("/preview-link", func(c *gin.Context) {
		u, err := svc.PreviewLink(c.Request.Context(), CallerFrom(c), id(c))
		if err != nil {
			abortErr(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"url": u})
	})
	g.GET("/events", func(c *gin.Context) { streamEvents(c, svc, srv.streams) })
}

// eventJSON is one SSE data line.
type eventJSON struct {
	Seq  int64           `json:"seq"`
	Type string          `json:"type"`
	At   time.Time       `json:"at"`
	Data json.RawMessage `json:"data"`
}

// streamEvents serves the session's events as SSE: persisted events carry
// "id: <seq>"; a client resumes with Last-Event-ID or ?after=.
func streamEvents(c *gin.Context, svc *session.Service, closed <-chan struct{}) {
	after := int64(0)
	for _, v := range []string{c.GetHeader("Last-Event-ID"), c.Query("after")} {
		if v == "" {
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			abort(c, http.StatusBadRequest, "INVALID_CURSOR", "Last-Event-ID and after are event sequence numbers")
			return
		}
		after = max(after, n)
	}
	ch, stop, err := svc.Subscribe(c.Request.Context(), CallerFrom(c), c.Param("id"), after)
	if err != nil {
		abortErr(c, err)
		return
	}
	defer stop()
	w := c.Writer
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	w.Flush()
	tick := time.NewTicker(sseHeartbeat)
	defer tick.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeEvent(w, ev); err != nil {
				return
			}
			w.Flush()
		case <-tick.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			w.Flush()
		case <-closed:
			return
		case <-c.Request.Context().Done():
			return
		}
	}
}

func writeEvent(w gin.ResponseWriter, ev ports.Event) error {
	data := ev.Data
	if len(data) == 0 {
		data = json.RawMessage("null")
	}
	b, err := json.Marshal(eventJSON{Seq: ev.Seq, Type: ev.Type, At: ev.At, Data: data})
	if err != nil {
		return err
	}
	var sb strings.Builder
	if ev.Seq > 0 {
		fmt.Fprintf(&sb, "id: %d\n", ev.Seq)
	}
	fmt.Fprintf(&sb, "event: %s\ndata: %s\n\n", ev.Type, b)
	_, err = w.WriteString(sb.String())
	return err
}
