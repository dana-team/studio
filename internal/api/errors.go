package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/ports"
)

// abort writes studio's error body: {"error": {"code": ..., "message": ...}}.
func abort(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}

// abortErr maps an error to a response. capp-backend's 4xx answers pass
// through with its message, which is meant for users; its 5xx become 502.
func abortErr(c *gin.Context, err error) {
	var be *cappbackend.Error
	switch {
	case errors.As(err, &be) && be.Status < 500:
		abort(c, be.Status, be.Code, be.Message)
	case errors.As(err, &be):
		abort(c, http.StatusBadGateway, "BACKEND_ERROR", be.Message)
	case errors.Is(err, ports.ErrNotFound):
		abort(c, http.StatusNotFound, "NOT_FOUND", "not found")
	case errors.Is(err, ports.ErrExists):
		abort(c, http.StatusConflict, "CONFLICT", err.Error())
	default:
		var ue *UserError
		if errors.As(err, &ue) {
			abort(c, ue.Status, ue.Code, ue.Message)
			return
		}
		_ = c.Error(err)
		abort(c, http.StatusInternalServerError, "INTERNAL", "internal error")
	}
}

// UserError is an error with a status and a message meant for the user.
type UserError struct {
	Status  int
	Code    string
	Message string
}

func (e *UserError) Error() string { return e.Message }
