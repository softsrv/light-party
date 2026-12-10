package handlers

import (
	"context"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/http/middleware"
)

type designServicer interface {
	List(ctx context.Context, userID, photoID uuid.UUID) ([]db.Design, error)
	Create(ctx context.Context, userID, photoID, submissionKey uuid.UUID, name string) (db.Design, error)
	Get(ctx context.Context, userID, designID uuid.UUID) (db.Design, error)
}

type designListPage struct {
	User          db.User
	PhotoID       uuid.UUID
	Designs       []db.Design
	SubmissionKey uuid.UUID
}

type designEditorPage struct {
	User   db.User
	Design db.Design
}

// DesignHandler serves the owner-only design pages and create form.
type DesignHandler struct {
	designs  designServicer
	renderer *TemplateRenderer
}

func NewDesignHandler(designs designServicer, renderer *TemplateRenderer) *DesignHandler {
	return &DesignHandler{designs: designs, renderer: renderer}
}

func (h *DesignHandler) List(w http.ResponseWriter, r *http.Request) {
	user, id, ok := designRequest(w, r)
	if !ok {
		return
	}
	designs, err := h.designs.List(r.Context(), user.ID, id)
	if err != nil {
		writeDesignError(w, r, err)
		return
	}
	h.renderer.Page(w, http.StatusOK, "designs/list.html", designListPage{
		User: user, PhotoID: id, Designs: designs, SubmissionKey: uuid.New(),
	})
}

func (h *DesignHandler) Create(w http.ResponseWriter, r *http.Request) {
	user, id, ok := designRequest(w, r)
	if !ok {
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		http.Error(w, "Invalid design form.", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "Design form is too large.", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Invalid design form.", http.StatusBadRequest)
		return
	}
	key, err := uuid.Parse(r.PostForm.Get("submission_key"))
	if err != nil || key == uuid.Nil {
		http.Error(w, "Invalid submission key. Reopen the designs page and try again.", http.StatusBadRequest)
		return
	}
	design, err := h.designs.Create(r.Context(), user.ID, id, key, r.PostForm.Get("name"))
	if err != nil {
		writeDesignError(w, r, err)
		return
	}
	http.Redirect(w, r, "/designs/"+design.ID.String(), http.StatusSeeOther)
}

func (h *DesignHandler) Editor(w http.ResponseWriter, r *http.Request) {
	user, id, ok := designRequest(w, r)
	if !ok {
		return
	}
	design, err := h.designs.Get(r.Context(), user.ID, id)
	if err != nil {
		writeDesignError(w, r, err)
		return
	}
	h.renderer.Page(w, http.StatusOK, "designs/editor.html", designEditorPage{User: user, Design: design})
}

func designRequest(w http.ResponseWriter, r *http.Request) (db.User, uuid.UUID, bool) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return db.User{}, uuid.Nil, false
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return db.User{}, uuid.Nil, false
	}
	return user, id, true
}

func writeDesignError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, app.ErrDesignNotFound):
		http.NotFound(w, r)
	case errors.Is(err, app.ErrDesignInvalid):
		http.Error(w, "Enter a design name of 1 to "+strconv.Itoa(app.MaxDesignNameLength)+" characters.", http.StatusBadRequest)
	default:
		slog.ErrorContext(r.Context(), "design request failed", "method", r.Method, "resource_id", r.PathValue("id"), "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}
