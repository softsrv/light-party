package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/http/handlers"
)

func TestCatalogPage_RendersEveryLightThroughThePartial(t *testing.T) {
	t.Parallel()
	h := handlers.NewCatalogHandler(newTestRenderer(t))

	protected, req := authedRequest(t, h.Page, uuid.New(), http.MethodGet, "/catalog")
	rr := httptest.NewRecorder()
	protected.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "catalog-page user:a@b.com") {
		t.Errorf("body does not come from the catalog page template: %q", body)
	}
	all := catalog.All()
	if len(all) == 0 {
		t.Fatal("catalog is empty")
	}
	for _, l := range all {
		if want := "[" + l.ID + "|" + l.Name + "]"; !strings.Contains(body, want) {
			t.Errorf("body has no entry %q", want)
		}
	}
	if got, want := strings.Count(body, "["), len(all); got != want {
		t.Errorf("body lists %d lights, want %d", got, want)
	}
}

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
