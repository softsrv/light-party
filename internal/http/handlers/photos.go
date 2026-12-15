package handlers

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/http/middleware"
)

// uploadReadTimeout replaces the server-wide ReadTimeout for photo uploads, so
// a large photo on a slow mobile connection isn't cut off mid-upload.
const uploadReadTimeout = 2 * time.Minute

// photoServicer defines the subset of app.PhotoService that PhotoHandler requires.
type photoServicer interface {
	Upload(ctx context.Context, userID uuid.UUID, r io.Reader) (app.Photo, error)
	List(ctx context.Context, userID uuid.UUID) ([]app.Photo, error)
	Open(ctx context.Context, userID, photoID uuid.UUID) (app.Photo, io.ReadCloser, error)
	Delete(ctx context.Context, userID, photoID uuid.UUID) error
	MaxBytes() int64
	PhotoAccept() string
	PhotoTypesLabel() string
}

// PhotoHandler serves the dashboard and the photo upload/view/delete endpoints.
type PhotoHandler struct {
	photos   photoServicer
	renderer *TemplateRenderer
}

// NewPhotoHandler constructs a PhotoHandler.
func NewPhotoHandler(photoSvc photoServicer, renderer *TemplateRenderer) *PhotoHandler {
	return &PhotoHandler{photos: photoSvc, renderer: renderer}
}

// Dashboard renders the dashboard with the user's photos.
func (h *PhotoHandler) Dashboard(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	photos, err := h.photos.List(r.Context(), user.ID)
	if err != nil {
		slog.ErrorContext(r.Context(), "list photos", "user_id", user.ID, "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	h.renderer.Page(w, http.StatusOK, "dashboard.html", map[string]any{
		"User":   user,
		"Photos": photos,
		"MaxMB":  h.photos.MaxBytes() >> 20,
		// The upload input's accept attribute and help text come from the
		// photo service's allow-list.
		"PhotoAccept": h.photos.PhotoAccept(),
		"PhotoTypes":  h.photos.PhotoTypesLabel(),
	})
}

// Upload accepts a multipart form with a single "photo" file field. The file is
// streamed straight to storage rather than buffered in memory or temp files.
func (h *PhotoHandler) Upload(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	// Best effort: not every ResponseWriter supports deadlines (e.g. recorders in tests).
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(uploadReadTimeout))

	_, err := h.uploadFirstPhoto(r, user.ID)
	if err != nil {
		msg, status := uploadErrorMessage(err, h.photos.MaxBytes(), h.photos.PhotoTypesLabel())
		if status == http.StatusInternalServerError {
			slog.ErrorContext(r.Context(), "upload photo", "user_id", user.ID, "error", err)
		}
		h.renderGallery(w, r, user.ID, status, msg)
		return
	}

	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		return
	}
	h.renderGallery(w, r, user.ID, http.StatusOK, "")
}

func (h *PhotoHandler) uploadFirstPhoto(r *http.Request, userID uuid.UUID) (app.Photo, error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return app.Photo{}, errNoPhoto
	}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return app.Photo{}, errNoPhoto
		}
		if err != nil {
			return app.Photo{}, err
		}
		if part.FormName() != "photo" || part.FileName() == "" {
			_ = part.Close()
			continue
		}
		defer func() { _ = part.Close() }()
		return h.photos.Upload(r.Context(), userID, part)
	}
}

var errNoPhoto = errors.New("no photo in request")

func uploadErrorMessage(err error, maxBytes int64, photoTypes string) (string, int) {
	var maxErr *http.MaxBytesError
	switch {
	case errors.Is(err, errNoPhoto):
		return "Choose a photo to upload.", http.StatusBadRequest
	case errors.Is(err, app.ErrPhotoTooLarge), errors.As(err, &maxErr):
		return "That photo is too large. The limit is " + strconv.FormatInt(maxBytes>>20, 10) + " MB.", http.StatusRequestEntityTooLarge
	case errors.Is(err, app.ErrPhotoUnsupported):
		return "Photos must be " + photoTypes + " images.", http.StatusUnsupportedMediaType
	case errors.Is(err, app.ErrPhotoLimitReached):
		return "You've reached the photo limit. Delete a photo to upload another.", http.StatusConflict
	default:
		return "Upload failed. Please try again.", http.StatusInternalServerError
	}
}

// Serve streams one of the authenticated user's photos. Other users' photos
// return 404, never 403, so photo IDs can't be probed for existence.
func (h *PhotoHandler) Serve(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	photoID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	photo, rc, err := h.photos.Open(r.Context(), user.ID, photoID)
	if err != nil {
		if !errors.Is(err, app.ErrPhotoNotFound) {
			slog.ErrorContext(r.Context(), "open photo", "photo_id", photoID, "error", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		http.NotFound(w, r)
		return
	}
	defer func() { _ = rc.Close() }()

	w.Header().Set("Content-Type", photo.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(photo.SizeBytes, 10))
	// Photo bytes never change for a given ID, so browsers may cache them, but
	// only privately: they're per-user content behind auth.
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if _, err := io.Copy(w, rc); err != nil {
		slog.WarnContext(r.Context(), "stream photo", "photo_id", photoID, "error", err)
	}
}

// Delete removes one of the authenticated user's photos and re-renders the gallery.
func (h *PhotoHandler) Delete(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	photoID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := h.photos.Delete(r.Context(), user.ID, photoID); err != nil {
		if errors.Is(err, app.ErrPhotoNotFound) {
			http.NotFound(w, r)
			return
		}
		slog.ErrorContext(r.Context(), "delete photo", "photo_id", photoID, "error", err)
		h.renderGallery(w, r, user.ID, http.StatusInternalServerError, "Failed to delete photo. Please try again.")
		return
	}
	h.renderGallery(w, r, user.ID, http.StatusOK, "")
}

func (h *PhotoHandler) renderGallery(w http.ResponseWriter, r *http.Request, userID uuid.UUID, status int, errMsg string) {
	photos, err := h.photos.List(r.Context(), userID)
	if err != nil {
		slog.ErrorContext(r.Context(), "list photos", "user_id", userID, "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	// HTMX only swaps 2xx responses by default; the error is shown inline.
	if r.Header.Get("HX-Request") == "true" {
		status = http.StatusOK
	}
	h.renderer.Partial(w, status, "partials/photo-gallery.html", map[string]any{
		"Photos": photos,
		"Error":  errMsg,
	})
}
