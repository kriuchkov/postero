package agent

import "github.com/go-faster/errors"

// Errors an agent call can fail with. Denials (ErrNotAllowed, ErrRateLimited)
// are recorded in the audit log as "denied" rather than "error": they are the
// policy working, not something broken.
var (
	// ErrNotAllowed means the policy does not grant what was asked: a tier, a
	// mailbox, a recipient.
	ErrNotAllowed = errors.New("not allowed by the agent policy")
	// ErrRateLimited means the agent has asked for as many sends as the policy
	// allows in an hour.
	ErrRateLimited = errors.New("send rate limit reached")
	// ErrInvalidRequest means the request itself is malformed or incomplete.
	ErrInvalidRequest = errors.New("invalid agent request")
	// ErrProposalNotFound means no proposal has the given id.
	ErrProposalNotFound = errors.New("proposal not found")
	// ErrNotPending means the proposal was already decided.
	ErrNotPending = errors.New("proposal is not pending")
)

// invalid wraps ErrInvalidRequest with what exactly was wrong.
func invalid(format string, args ...any) error {
	return errors.Wrapf(ErrInvalidRequest, format, args...)
}

// denied wraps ErrNotAllowed with what exactly the policy refused.
func denied(format string, args ...any) error {
	return errors.Wrapf(ErrNotAllowed, format, args...)
}
