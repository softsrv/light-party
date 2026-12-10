package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/softsrv/light-party/internal/http/handlers"
)

// The authenticated render (a verified user, resolved by the real user lookup,
// sees every light) is proven on the real database by
// internal/http/router_catalog_integration_test.go.

func TestCatalogPage_NoUserRedirectsToLogin(t *testing.T) {
	t.Parallel()
	h := handlers.NewCatalogHandler(newTestRenderer(t))

	rr := httptest.NewRecorder()
	h.Page(rr, httptest.NewRequest(http.MethodGet, "/catalog", nil))

	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/login" {
		t.Fatalf("status = %d location = %q, want 303 /login", rr.Code, rr.Header().Get("Location"))
	}
	if strings.Contains(rr.Body.String(), "catalog-page") {
		t.Errorf("catalog content rendered without a user: %q", rr.Body.String())
	}
}
