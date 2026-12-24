package api

import "errors"

var (
	ErrNotFound          = errors.New("job not found")
	ErrJobFinished       = errors.New("job already finished")
	ErrReferenceCapacity = errors.New("too many active image references")
)

// Both sides of the service boundary use local messages. A wrapped server
// error or an untrusted response can contain credentials and file paths.
func serviceErrorMessage(code string) string {
	switch code {
	case "invalid_argument":
		return "invalid job request"
	case "not_found":
		return ErrNotFound.Error()
	case "job_finished":
		return ErrJobFinished.Error()
	case "reference_capacity":
		return ErrReferenceCapacity.Error()
	case "internal_error":
		return "internal service error"
	default:
		return "service request failed"
	}
}
