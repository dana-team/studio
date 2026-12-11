package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/jobs"
)

// jobRunLimit caps one job run.
const jobRunLimit = 4 * time.Minute

// JobRunner runs a background job (jobs.Runner).
type JobRunner interface {
	Run(ctx context.Context, name string) (jobs.Report, error)
}

// RegisterJobs adds POST /internal/jobs/:name, outside /api/v1 and its
// identity middleware: the scheduler authenticates with the shared
// STUDIO_JOBS_TOKEN, which is no capp-backend token. With an empty token
// the route does not exist.
func RegisterJobs(srv *Server, token string, r JobRunner) {
	if token == "" {
		return
	}
	// Compare digests: ConstantTimeCompare returns early on a length
	// mismatch, which would tell a caller the token's length.
	want := sha256.Sum256([]byte(token))
	var mu sync.Mutex
	running := map[string]bool{}
	srv.POST("/internal/jobs/:name", func(c *gin.Context) {
		got, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		gotSum := sha256.Sum256([]byte(got))
		if !ok || subtle.ConstantTimeCompare(gotSum[:], want[:]) != 1 {
			abort(c, http.StatusUnauthorized, "UNAUTHORIZED", "a valid jobs token is required")
			return
		}
		name := c.Param("name")
		if !jobs.Known(name) {
			abort(c, http.StatusNotFound, "NOT_FOUND", "unknown job")
			return
		}
		mu.Lock()
		if running[name] {
			mu.Unlock()
			abort(c, http.StatusConflict, "JOB_RUNNING", "the job is already running")
			return
		}
		running[name] = true
		mu.Unlock()
		defer func() { mu.Lock(); delete(running, name); mu.Unlock() }()

		// The run outlives a scheduler that gives up waiting, up to the cap.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), jobRunLimit)
		defer cancel()
		rep, err := r.Run(ctx, name)
		if err != nil {
			if errors.Is(err, jobs.ErrUnknownJob) {
				abort(c, http.StatusNotFound, "NOT_FOUND", "unknown job")
				return
			}
			srv.s.d.Log.Error("job failed", "job", name, "error", err)
			abort(c, http.StatusInternalServerError, "JOB_FAILED", err.Error())
			return
		}
		if rep.Failed > 0 {
			srv.s.d.Log.Warn("job finished with failures", "job", name, "done", rep.Done, "failed", rep.Failed, "errors", rep.Errors)
		} else {
			srv.s.d.Log.Info("job finished", "job", name, "done", rep.Done, "skipped", rep.Skipped)
		}
		c.JSON(http.StatusOK, rep)
	})
}
