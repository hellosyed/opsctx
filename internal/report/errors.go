// Package report holds what opsctx prints: the result document, the error
// format, the exit codes, and the code that keeps a document within its size.
package report

import "errors"

// Code names a kind of failure. Codes and their exit codes are part of the
// documented interface: see docs/output.md.
type Code string

const (
	CodeInternal    Code = "internal"
	CodeUsage       Code = "usage"
	CodeAmbiguous   Code = "ambiguous"
	CodeNotFound    Code = "not_found"
	CodeAuth        Code = "auth"
	CodeUnreachable Code = "unreachable"
	CodeTimeout     Code = "timeout"
	CodeRejected    Code = "rejected"
	CodeBadResponse Code = "bad_response"
	CodeTooLarge    Code = "too_large"
)

const (
	ExitOK          = 0
	ExitInternal    = 1
	ExitUsage       = 2
	ExitNotFound    = 3
	ExitAuth        = 4
	ExitUnreachable = 5
	ExitPartial     = 6
	ExitBackend     = 7
)

// Exit returns the exit code of a command that failed with c.
func (c Code) Exit() int {
	switch c {
	case CodeUsage, CodeAmbiguous:
		return ExitUsage
	case CodeNotFound:
		return ExitNotFound
	case CodeAuth:
		return ExitAuth
	case CodeUnreachable, CodeTimeout:
		return ExitUnreachable
	case CodeRejected, CodeBadResponse, CodeTooLarge:
		return ExitBackend
	case CodeInternal:
		return ExitInternal
	}
	return ExitInternal
}

// Error is a failure as it is shown to the user.
type Error struct {
	Code    Code   `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
	// Backend is "prometheus" or "alertmanager" when one of them caused it.
	Backend string `json:"backend,omitempty"`
	// Section is the part of a bundle that is missing because of this error.
	Section string `json:"section,omitempty"`
	// Candidates are the alerts to choose from when the code is "ambiguous".
	Candidates      []Candidate `json:"candidates,omitempty"`
	CandidatesTotal int         `json:"candidates_total,omitempty"`
}

// Candidate is one of several alerts that fit what the user asked for.
type Candidate struct {
	Fingerprint string            `json:"fingerprint"`
	StartsAt    string            `json:"starts_at"`
	Labels      map[string]string `json:"labels"`
}

func (e *Error) Error() string { return e.Message }

// AsError returns err as an *Error. Anything else is an internal error.
func AsError(err error) *Error {
	if e, ok := errors.AsType[*Error](err); ok {
		return e
	}
	return &Error{Code: CodeInternal, Message: err.Error()}
}

// Usage returns an error for a command line or setting that is wrong.
func Usage(message, hint string) *Error {
	return &Error{Code: CodeUsage, Message: message, Hint: hint}
}
