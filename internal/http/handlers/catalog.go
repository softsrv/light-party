package handlers

import (
	"net/http"

	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/http/middleware"
)

// CatalogHandler serves the page listing the built-in light catalog. The
// catalog is fixed data compiled into the app, so the handler reads it
// directly: there is no service or database behind it.
type CatalogHandler struct {
	renderer *TemplateRenderer
}

// NewCatalogHandler constructs a CatalogHandler.
func NewCatalogHandler(renderer *TemplateRenderer) *CatalogHandler {
	return &CatalogHandler{renderer: renderer}
}

// Page renders the catalog page with every built-in light.
func (h *CatalogHandler) Page(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	h.renderer.Page(w, http.StatusOK, "catalog.html", map[string]any{
		"User":   user,
		"Lights": catalog.All(),
	})
}
