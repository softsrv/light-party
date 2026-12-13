package app

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrInvalidCredentials            = errors.New("invalid email or password")
	ErrAccountLocked                 = errors.New("account is temporarily locked")
	ErrUserNotFound                  = errors.New("user not found")
	ErrTokenNotFound                 = errors.New("token not found")
	ErrTokenRevoked                  = errors.New("token has been revoked")
	ErrTokenExpired                  = errors.New("token has expired")
	ErrTokenInvalid                  = errors.New("token is invalid")
	ErrTokenUsed                     = errors.New("token has already been used")
	ErrEmailAlreadyVerified          = errors.New("email is already verified")
	ErrForbidden                     = errors.New("access denied")
	ErrPhotoNotFound                 = errors.New("photo not found")
	ErrPhotoTooLarge                 = errors.New("photo is too large")
	ErrPhotoUnsupported        error = unsupportedPhotoError{}
	ErrPhotoLimitReached             = errors.New("photo limit reached")
	ErrDesignNotFound                = errors.New("design not found")
	ErrDesignInvalid                 = errors.New("invalid design")
	ErrDesignPlacementsInvalid       = errors.New("invalid layout")
	// ErrDesignSubmissionReused means a create form's submission key was
	// already spent on a design with a different name.
	ErrDesignSubmissionReused = errors.New("design form already used")
)

// unsupportedPhotoError is ErrPhotoUnsupported's type. Its message is built
// from the photo allow-list each time it is read, so it always names the types
// Upload accepts.
type unsupportedPhotoError struct{}

func (unsupportedPhotoError) Error() string {
	return "photo must be a " + photoTypesLabel() + " image"
}

// RateLimitedError is returned when an operation is attempted too frequently.
// RetryAt is the earliest time the caller may try again.
type RateLimitedError struct {
	RetryAt time.Time
}

func (e RateLimitedError) Error() string {
	return fmt.Sprintf("rate limited: retry after %s", e.RetryAt.Format(time.RFC3339))
}
