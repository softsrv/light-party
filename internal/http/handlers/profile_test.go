package handlers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/http/handlers"
)

// stubProfileAuth implements the (unexported) profileAuthServicer interface.
type stubProfileAuth struct{ minLen int }

func (s stubProfileAuth) ChangePassword(context.Context, uuid.UUID, string, string) error {
	return nil
}

func (s stubProfileAuth) PasswordMinLen() int { return s.minLen }

type stubProfileUsers struct{}

func (stubProfileUsers) DeleteAccount(context.Context, uuid.UUID) error { return nil }

// TestProfilePage_MinLengthFromService renders the profile page through the
// real handler and production template: only new_password carries the
// configured minimum.
func TestProfilePage_MinLengthFromService(t *testing.T) {
	t.Parallel()
	for _, n := range []int{12, 6} {
		h := handlers.NewProfileHandler(stubProfileAuth{minLen: n}, stubProfileUsers{}, productionRenderer(t), false)
		protected, req := authedRequest(t, h.ProfilePage, uuid.New(), http.MethodGet, "/profile")
		rr := httptest.NewRecorder()
		protected.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rr.Code)
		}
		inputs := inputsByName(t, rr.Body.String())
		if got := inputs["new_password"]["minlength"]; got != strconv.Itoa(n) {
			t.Errorf("min %d: new_password minlength = %q", n, got)
		}
		for _, name := range []string{"current_password", "confirm_password"} {
			attrs, ok := inputs[name]
			if !ok {
				t.Fatalf("input %s missing", name)
			}
			if _, has := attrs["minlength"]; has {
				t.Errorf("%s must not carry minlength", name)
			}
		}
	}
}
