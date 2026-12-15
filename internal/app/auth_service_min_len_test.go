package app_test

import (
	"context"
	"errors"
	"testing"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/users"
)

func TestAuthService_PasswordMinLen(t *testing.T) {
	t.Parallel()
	for _, n := range []int{6, 12} {
		svc := app.NewAuthService(nil, nil, nil, app.AuthServiceConfig{BCryptCost: 4, PasswordMinLen: n})
		if got := svc.PasswordMinLen(); got != n {
			t.Errorf("PasswordMinLen() = %d, want %d", got, n)
		}
	}
}

// The value the getter reports is the one validation enforces: a password one
// character short is refused before any database access (nil queries).
func TestAuthService_PasswordMinLenIsEnforced(t *testing.T) {
	t.Parallel()
	svc := app.NewAuthService(nil, nil, nil, app.AuthServiceConfig{BCryptCost: 4, PasswordMinLen: 12})
	short := "abcdefghijk" // 11 characters
	err := svc.CompletePasswordReset(context.Background(), "tok", short)
	if !errors.Is(err, users.ErrPasswordTooShort) {
		t.Fatalf("CompletePasswordReset accepted a password shorter than PasswordMinLen: %v", err)
	}
	if _, err := svc.Register(context.Background(), "a@b.com", short); !errors.Is(err, users.ErrPasswordTooShort) {
		t.Fatalf("Register accepted a password shorter than PasswordMinLen: %v", err)
	}
}
