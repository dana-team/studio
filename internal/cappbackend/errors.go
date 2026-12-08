package cappbackend

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrIdentityUnsupported: capp-backend runs in passthrough mode, where it
// verifies no username (whoami answers 501).
var ErrIdentityUnsupported = errors.New("capp-backend runs in passthrough mode; studio needs openshift or ldap auth")

// Error is a non-2xx answer from capp-backend. Message is capp-backend's own,
// safe to show to the user.
type Error struct {
	Status  int
	Code    string
	Message string
	Method  string
	Path    string
}

func (e *Error) Error() string {
	return fmt.Sprintf("capp-backend %s %s: %d %s: %s", e.Method, e.Path, e.Status, e.Code, e.Message)
}

func statusIs(err error, status int) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == status
}

func IsNotFound(err error) bool     { return statusIs(err, http.StatusNotFound) }
func IsConflict(err error) bool     { return statusIs(err, http.StatusConflict) }
func IsUnauthorized(err error) bool { return statusIs(err, http.StatusUnauthorized) }
func IsForbidden(err error) bool    { return statusIs(err, http.StatusForbidden) }
