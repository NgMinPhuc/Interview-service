// Package domain holds the pure domain entities, value objects, and errors for
// the Interview service. It depends on the Go standard library only.
package domain

import (
	"errors"
	"fmt"
	"strings"
)

// Error is a domain error with a stable machine-readable Code. Match with
// errors.Is against the sentinels below (comparison is by Code), never by message.
// Message is static and safe to show to clients.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Is reports whether target is a domain error with the same Code.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// Stable error codes (used as ErrorInfo.reason at the transport boundary).
const (
	CodeInvalidArgument      = "INVALID_ARGUMENT"
	CodeUnauthenticated      = "UNAUTHENTICATED"
	CodeAuthUnavailable      = "AUTH_UNAVAILABLE"
	CodePermissionDenied     = "PERMISSION_DENIED"
	CodeSessionNotFound      = "SESSION_NOT_FOUND"
	CodeReportNotFound       = "REPORT_NOT_FOUND"
	CodeReportNotReady       = "REPORT_NOT_READY"
	CodeStateConflict        = "STATE_VERSION_CONFLICT"
	CodeSessionCompleted     = "SESSION_COMPLETED"
	CodeNoQuestionsAvailable = "NO_QUESTIONS_AVAILABLE"
	CodeAIUnavailable        = "AI_UNAVAILABLE"
	CodeAITimeout            = "AI_TIMEOUT"
	CodeAIResourceExhausted  = "AI_RESOURCE_EXHAUSTED"
	CodeAIFailedPrecondition = "AI_FAILED_PRECONDITION"
	CodeAIFailed             = "AI_FAILED"
	CodeCVUnavailable        = "CV_UNAVAILABLE"
	CodeCVNotFound           = "CV_NOT_FOUND"
	CodeCVRejected           = "CV_REJECTED"
	CodeUserPurged           = "USER_PURGED"
	CodeInternal             = "INTERNAL"
)

// Sentinel errors. Wrap with fmt.Errorf("context: %w", ErrX) to add context.
var (
	ErrInvalidArgument      = &Error{CodeInvalidArgument, "invalid argument"}
	ErrUnauthenticated      = &Error{CodeUnauthenticated, "missing or invalid credentials"}
	ErrAuthUnavailable      = &Error{CodeAuthUnavailable, "authentication service unavailable"}
	ErrPermissionDenied     = &Error{CodePermissionDenied, "permission denied"}
	ErrSessionNotFound      = &Error{CodeSessionNotFound, "session not found"}
	ErrReportNotFound       = &Error{CodeReportNotFound, "report not found"}
	ErrReportNotReady       = &Error{CodeReportNotReady, "report is not ready"}
	ErrStateConflict        = &Error{CodeStateConflict, "session state was modified concurrently; retry"}
	ErrSessionCompleted     = &Error{CodeSessionCompleted, "session is already completed"}
	ErrNoQuestionsAvailable = &Error{CodeNoQuestionsAvailable, "no questions available"}
	ErrAIUnavailable        = &Error{CodeAIUnavailable, "AI service unavailable"}
	ErrAITimeout            = &Error{CodeAITimeout, "AI service timed out"}
	ErrAIResourceExhausted  = &Error{CodeAIResourceExhausted, "AI service is throttled"}
	ErrAIFailedPrecondition = &Error{CodeAIFailedPrecondition, "AI service rejected request precondition"}
	ErrAIFailed             = &Error{CodeAIFailed, "AI service failed to produce a valid result"}
	ErrCVUnavailable        = &Error{CodeCVUnavailable, "CV service unavailable"}
	ErrCVNotFound           = &Error{CodeCVNotFound, "CV or JD not found"}
	ErrCVRejected           = &Error{CodeCVRejected, "CV service permanently rejected the request"}
	ErrUserPurged           = &Error{CodeUserPurged, "user account has been deleted"}
	ErrInternal             = &Error{CodeInternal, "internal error"}
)

// Invalid builds an INVALID_ARGUMENT error whose safe message names the field and rule.
func Invalid(field, rule string) *Error {
	return &Error{CodeInvalidArgument, fmt.Sprintf("%s: %s", field, rule)}
}

// NoQuestionsAvailable builds a NO_QUESTIONS_AVAILABLE error listing any out-of-KB skills.
func NoQuestionsAvailable(outOfKBSkills []SkillRef) *Error {
	names := make([]string, 0, len(outOfKBSkills))
	for _, s := range outOfKBSkills {
		switch {
		case s.Name != "":
			names = append(names, s.Name)
		case s.SkillID != "":
			names = append(names, s.SkillID)
		}
	}
	if len(names) == 0 {
		return ErrNoQuestionsAvailable
	}
	return &Error{
		Code:    CodeNoQuestionsAvailable,
		Message: "no questions available for skills: " + strings.Join(names, ", "),
	}
}

// IsRetryableAI reports whether an AI error leaves the session state unchanged
// and safe for the candidate to retry.
func IsRetryableAI(err error) bool {
	for _, target := range []*Error{ErrAITimeout, ErrAIUnavailable, ErrAIResourceExhausted, ErrAIFailed} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// IsPermanentCV reports whether a CV error will not succeed on retry
// (the request itself or the caller credentials are rejected).
func IsPermanentCV(err error) bool { return errors.Is(err, ErrCVRejected) }
