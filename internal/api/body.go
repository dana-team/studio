package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

const (
	// maxMessageBody: a message is at most 64 KiB of text (the session
	// service checks that); JSON escapes can make its body several times longer.
	maxMessageBody = 512 << 10
	// maxSmallBody bounds bodies of a few fields, such as an app name.
	maxSmallBody = 8 << 10
)

// bindJSON decodes the JSON body into v, reading at most limit bytes: a
// larger body answers 413 TOO_LARGE before it is read whole, a malformed one
// 400 INVALID_BODY with hint. It reports whether v was filled.
func bindJSON(c *gin.Context, v any, limit int64, hint string) bool {
	err := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit)).Decode(v)
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		abort(c, http.StatusRequestEntityTooLarge, "TOO_LARGE", "the request body is too large")
		return false
	case err != nil:
		abort(c, http.StatusBadRequest, "INVALID_BODY", hint)
		return false
	}
	return true
}
