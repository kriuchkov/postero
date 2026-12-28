package errors

import (
	stderrors "errors"
	"fmt"
)

// DomainError represents a domain-specific error
type DomainError struct {
	Code    string
	Message string
	Err     error
}

// NewDomainError creates a new domain error
func NewDomainError(code, message string, err error) DomainError {
	return DomainError{
		Code:    code,
		Message: message,
		Err:     err,
	}
}

func (e DomainError) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

func (e DomainError) Unwrap() error {
	return e.Err
}

// Common domain errors
var (
	ErrMessageNotFound       = stderrors.New("message not found")
	ErrAccountNotFound       = stderrors.New("account not found")
	ErrInvalidEmailFormat    = stderrors.New("invalid email format")
	ErrConnectionFailed      = stderrors.New("connection failed")
	ErrAuthenticationFailed  = stderrors.New("authentication failed")
	ErrEmptySubject          = stderrors.New("subject cannot be empty")
	ErrNoRecipients          = stderrors.New("no recipients specified")
	ErrAttachmentsTooLarge   = stderrors.New("more than mail servers take")
	ErrPasswordNotConfigured = stderrors.New("password is not configured")
	ErrSnapshotNil           = stderrors.New("snapshot is nil")
)

func MessageNotFound(id string) error {
	return NewDomainError("message_not_found", fmt.Sprintf("message %s not found", id), ErrMessageNotFound)
}

func AccountNotFound(account string) error {
	return NewDomainError("account_not_found", fmt.Sprintf("account %q not found", account), ErrAccountNotFound)
}

func PasswordNotConfigured(account string) error {
	return NewDomainError(
		"password_not_configured",
		fmt.Sprintf("account %s password is not configured", account),
		ErrPasswordNotConfigured,
	)
}

// NoRecipients reports a message that has nobody to go to: no to, cc or bcc.
func NoRecipients() error {
	return NewDomainError("no_recipients", "the message has no recipients", ErrNoRecipients)
}

// AttachmentsTooLarge reports a message whose files come to total bytes, over
// the limit.
func AttachmentsTooLarge(total, limit int64) error {
	const megabyte = 1 << 20
	return NewDomainError(
		"attachments_too_large",
		fmt.Sprintf("the files come to %.1f MB, over the limit of %d MB", float64(total)/megabyte, limit/megabyte),
		ErrAttachmentsTooLarge,
	)
}

func SnapshotNil() error {
	return NewDomainError("snapshot_nil", "snapshot is nil", ErrSnapshotNil)
}

// ConnectionFailed reports that server could not be reached at all (the dial
// failed: refused, timed out, no route). Nothing was done there, so the
// operation can be tried again; errors.Is matches ErrConnectionFailed.
func ConnectionFailed(server string, cause error) error {
	return NewDomainError("connection_failed", "can't reach "+server, connectionError{cause: cause})
}

// connectionError keeps the dial's own reason in the message and matches
// both ErrConnectionFailed and the cause.
type connectionError struct{ cause error }

func (c connectionError) Error() string {
	if c.cause == nil {
		return ErrConnectionFailed.Error()
	}
	return c.cause.Error()
}

func (c connectionError) Unwrap() []error { return []error{ErrConnectionFailed, c.cause} }
