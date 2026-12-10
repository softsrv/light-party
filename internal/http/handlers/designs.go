package handlers

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/http/middleware"
)

type designServicer interface {
	List(ctx context.Context, userID, photoID uuid.UUID) ([]app.Design, error)
	Create(ctx context.Context, userID, photoID, submissionKey uuid.UUID, name string) (app.Design, error)
	Get(ctx context.Context, userID, designID uuid.UUID) (app.EditorDesign, error)
	SavePlacements(ctx context.Context, userID, designID uuid.UUID, layout []app.Placement) error
}

type designListPage struct {
	User          app.User
	PhotoID       uuid.UUID
	Designs       []app.Design
	SubmissionKey uuid.UUID
	Error         string
}

type designEditorPage struct {
	User   app.User
	Design app.EditorDesign
	Marks  []placementMark
	// Lights is the picker's content: every built-in catalog light.
	Lights []catalog.Light
	// MaxPlacements is the most lights a layout may hold; the script stops there.
	MaxPlacements int
	// LayoutJSON is the saved layout the editor script starts from, in the
	// same shape the save route accepts.
	LayoutJSON string
	// Geometry sizes the server-drawn marks; GeometryJSON is the same value
	// rendered for design-editor.js, which draws marks from it and keeps no
	// copy of its own.
	Geometry     markGeometry
	GeometryJSON string
}

// markGeometry is the one owner of an editor mark's sizes, in screen pixels:
// the template draws with these fields and the script reads them from the
// page (data-mark-geometry), so the two renderers cannot drift apart.
type markGeometry struct {
	DotR       int `json:"dot_r"`       // a single point's dot radius
	RunStroke  int `json:"run_stroke"`  // a line run's stroke width
	RingR      int `json:"ring_r"`      // an end handle ring's radius
	RingStroke int `json:"ring_stroke"` // its stroke width; it is hit from RingR-RingStroke/2 to RingR+RingStroke/2
	ControlR   int `json:"control_r"`   // the delete control's radius
	// DeleteOffset is how far, on each axis, the delete control sits from
	// end 2, on the side away from end 1. DeleteTieX and DeleteTieY are the
	// side (+1 right or down, -1 left or up) when the ends share that axis.
	DeleteOffset int `json:"delete_offset"`
	DeleteTieX   int `json:"delete_tie_x"`
	DeleteTieY   int `json:"delete_tie_y"`
}

// editorMarkGeometry gives a single point its delete control right and up.
var editorMarkGeometry = markGeometry{
	DotR: 3, RunStroke: 4, RingR: 6, RingStroke: 6, ControlR: 9,
	DeleteOffset: 18, DeleteTieX: 1, DeleteTieY: -1,
}

// deleteOffset returns the delete control's pixel offset from end 2: on the
// side away from end 1 on each axis, or the tie side where the ends share an
// axis. The control is then at least DeleteOffset from end 1 on an axis, and
// the run's nearest point to it is end 2, so it never covers the run or
// either end handle.
func (g markGeometry) deleteOffset(x1, y1, x2, y2 float64) (dx, dy int) {
	return awaySide(x1, x2, g.DeleteTieX) * g.DeleteOffset, awaySide(y1, y2, g.DeleteTieY) * g.DeleteOffset
}

func awaySide(a, b float64, tie int) int {
	switch {
	case b > a:
		return 1
	case b < a:
		return -1
	default:
		return tie
	}
}

type placementMark struct {
	LightID string
	Hex     string // the catalog colour; empty for a light the catalog does not know
	// X1..Y2 are percentages of the photo for drawing; RX1..RY2 are the stored
	// fractions, carried to the script as data attributes.
	X1, Y1, X2, Y2     float64
	RX1, RY1, RX2, RY2 float64
	Dot                bool
	// DX, DY are the delete control's pixel offset from end 2.
	DX, DY int
}

func placementMarks(layout []app.Placement) []placementMark {
	marks := make([]placementMark, 0, len(layout))
	for _, p := range layout {
		light, _ := catalog.Get(p.LightID)
		dx, dy := editorMarkGeometry.deleteOffset(p.X1, p.Y1, p.X2, p.Y2)
		marks = append(marks, placementMark{
			LightID: p.LightID, Hex: light.Hex,
			X1: p.X1 * 100, Y1: p.Y1 * 100, X2: p.X2 * 100, Y2: p.Y2 * 100,
			RX1: p.X1, RY1: p.Y1, RX2: p.X2, RY2: p.Y2,
			Dot: p.X1 == p.X2 && p.Y1 == p.Y2,
			DX:  dx, DY: dy,
		})
	}
	return marks
}

// DesignHandler serves the owner-only design pages and writes.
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
	h.renderList(w, r, user, id, http.StatusOK, "")
}

// designFormReusedMessage is shown when a create form's spent submission key
// arrives with a different name (for example a form restored by browser Back).
const designFormReusedMessage = "That form was already used to create a design. Nothing new was created; enter the name again in this fresh form."

// renderList renders the photo's designs with a freshly minted submission key.
// The page is never cached, so Back reloads it with a new key.
func (h *DesignHandler) renderList(w http.ResponseWriter, r *http.Request, user app.User, photoID uuid.UUID, status int, formError string) {
	designs, err := h.designs.List(r.Context(), user.ID, photoID)
	if err != nil {
		writeDesignError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderer.Page(w, status, "designs/list.html", designListPage{
		User: user, PhotoID: photoID, Designs: designs, SubmissionKey: uuid.New(), Error: formError,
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
	if errors.Is(err, app.ErrDesignSubmissionReused) {
		h.renderList(w, r, user, id, http.StatusConflict, designFormReusedMessage)
		return
	}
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
	layout := design.Layout
	if layout == nil {
		layout = []app.Placement{}
	}
	// A layout the script cannot read would show an empty editor, and a Save
	// from it would wipe the stored layout, so fail the page instead.
	layoutJSON, err := json.Marshal(layout)
	if err != nil {
		slog.ErrorContext(r.Context(), "encode design layout", "resource_id", id.String(), "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	geometryJSON, err := json.Marshal(editorMarkGeometry)
	if err != nil {
		slog.ErrorContext(r.Context(), "encode mark geometry", "resource_id", id.String(), "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	h.renderer.Page(w, http.StatusOK, "designs/editor.html", designEditorPage{
		User: user, Design: design, Marks: placementMarks(layout),
		Lights: catalog.All(), MaxPlacements: app.MaxDesignPlacements, LayoutJSON: string(layoutJSON),
		Geometry: editorMarkGeometry, GeometryJSON: string(geometryJSON),
	})
}

func (h *DesignHandler) SavePlacements(w http.ResponseWriter, r *http.Request) {
	user, id, ok := designRequest(w, r)
	if !ok {
		return
	}
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/json" {
		http.Error(w, "Send a layout with Content-Type application/json.", http.StatusUnsupportedMediaType)
		return
	}
	// Read to EOF within the router's cap before accepting any JSON, including
	// trailing whitespace. An oversized body never reaches the service.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "Layout body is too large.", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Could not read layout body.", http.StatusBadRequest)
		return
	}
	layout, err := decodePlacements(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.designs.SavePlacements(r.Context(), user.ID, id, layout); err != nil {
		writeDesignError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodePlacements(body []byte) ([]app.Placement, error) {
	// Pointers distinguish absent or null fields from valid zero coordinates.
	type placementInput struct {
		LightID *string  `json:"light_id"`
		X1      *float64 `json:"x1"`
		Y1      *float64 `json:"y1"`
		X2      *float64 `json:"x2"`
		Y2      *float64 `json:"y2"`
	}
	var input struct {
		Placements *[]placementInput `json:"placements"`
	}
	if err := json.Unmarshal(body, &input, json.RejectUnknownMembers(true)); err != nil {
		return nil, errors.New("invalid JSON layout: expected a placements array of objects with string light_id and numeric x1, y1, x2, y2")
	}
	if input.Placements == nil {
		return nil, errors.New("the placements field must be an array; use [] to clear the layout")
	}
	layout := make([]app.Placement, 0, len(*input.Placements))
	for i, p := range *input.Placements {
		if p.LightID == nil || p.X1 == nil || p.Y1 == nil || p.X2 == nil || p.Y2 == nil {
			return nil, fmt.Errorf("placement %d requires light_id, x1, y1, x2 and y2", i+1)
		}
		layout = append(layout, app.Placement{LightID: *p.LightID, X1: *p.X1, Y1: *p.Y1, X2: *p.X2, Y2: *p.Y2})
	}
	return layout, nil
}

func designRequest(w http.ResponseWriter, r *http.Request) (app.User, uuid.UUID, bool) {
	user, ok := middleware.UserFromContext(r.Context())
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return app.User{}, uuid.Nil, false
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return app.User{}, uuid.Nil, false
	}
	return user, id, true
}

func writeDesignError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, app.ErrDesignNotFound):
		http.NotFound(w, r)
	case errors.Is(err, app.ErrDesignPlacementsInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, app.ErrDesignInvalid):
		http.Error(w, "Enter a design name of 1 to "+strconv.Itoa(app.MaxDesignNameLength)+" characters.", http.StatusBadRequest)
	default:
		slog.ErrorContext(r.Context(), "design request failed", "method", r.Method, "resource_id", r.PathValue("id"), "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}
