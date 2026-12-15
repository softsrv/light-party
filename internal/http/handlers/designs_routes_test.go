package handlers_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/internal/http/middleware"
)

type placementSaveStub struct {
	// Only SavePlacements should be used by the save handler.
	unusedDesignMethods
	save func(context.Context, uuid.UUID, uuid.UUID, []app.Placement) error
}

func (s placementSaveStub) SavePlacements(ctx context.Context, userID, designID uuid.UUID, draft app.DesignDraft) error {
	return s.save(ctx, userID, designID, draft.Layout)
}

type createListStub struct {
	unusedDesignMethods
	designs   []app.Design
	createErr error
}

func (s createListStub) List(context.Context, uuid.UUID, uuid.UUID) ([]app.Design, error) {
	return s.designs, nil
}

func (s createListStub) Create(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, string) (app.Design, error) {
	return app.Design{}, s.createErr
}

func (s createListStub) SavePlacements(context.Context, uuid.UUID, uuid.UUID, app.DesignDraft) error {
	return nil
}

func TestDesignListNoStore(t *testing.T) {
	userID, photoID := uuid.New(), uuid.New()
	photoDesigns := "/photos/" + photoID.String() + "/designs"
	design := app.Design{ID: uuid.New(), Name: "Roof line"}
	renderer := productionRenderer(t)
	for _, tc := range []struct {
		name    string
		designs []app.Design
	}{
		{name: "populated", designs: []app.Design{design}},
		{name: "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := handlers.NewDesignHandler(createListStub{designs: tc.designs}, renderer)
			protected, req := authedRequest(t, h.List, userID, http.MethodGet, photoDesigns)
			req.SetPathValue("id", photoID.String())
			w := httptest.NewRecorder()
			protected.ServeHTTP(w, req)
			if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("got %d Cache-Control=%q body %q", w.Code, w.Header().Get("Cache-Control"), w.Body)
			}
			main := shellElement(t, w.Body.String(), "main")
			assertContains(t, shellElement(t, main, "h1"), `>Designs for this photo</h1>`)
			back := shellElement(t, shellElement(t, main, "header"), "a")
			assertBrowseAttrs(t, back, "a", map[string]string{"href": "/dashboard"})
			assertContains(t, back, "Back to gallery")
			assertDesignCreateForm(t, main, photoDesigns)
			if len(tc.designs) == 0 {
				assertContains(t, shellElement(t, main, "p"), `>No designs yet.</p>`)
			} else {
				assertDesignListCard(t, main, design)
			}
		})
	}
	t.Run("renders the supplied key", func(t *testing.T) {
		key := uuid.New()
		body := renderPage(t, renderer, "designs/list.html", map[string]any{
			"PhotoID": photoID, "SubmissionKey": key,
		})
		if got := assertDesignCreateForm(t, shellElement(t, body, "main"), photoDesigns); got != key {
			t.Error("create form did not render the supplied submission key")
		}
	})
}

func TestDesignCreateReusedSubmission(t *testing.T) {
	userID, photoID := uuid.New(), uuid.New()
	spent := uuid.New()
	photoDesigns := "/photos/" + photoID.String() + "/designs"
	design := app.Design{ID: uuid.New(), Name: "Roof line"}
	h := handlers.NewDesignHandler(createListStub{designs: []app.Design{design}, createErr: app.ErrDesignSubmissionReused}, productionRenderer(t))
	protected, req := authedRequest(t, h.Create, userID, http.MethodPost, photoDesigns)
	req.SetPathValue("id", photoID.String())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Body = io.NopCloser(strings.NewReader("name=Porch&submission_key=" + spent.String()))
	w := httptest.NewRecorder()
	protected.ServeHTTP(w, req)
	body := w.Body.String()
	if w.Code != http.StatusConflict || w.Header().Get("Location") != "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d Location=%q Cache-Control=%q", w.Code, w.Header().Get("Location"), w.Header().Get("Cache-Control"))
	}
	main := shellElement(t, body, "main")
	assertContains(t, main, `role="alert"`, `<span>That form was already used to create a design.`)
	assertDesignListCard(t, main, design)
	if key := assertDesignCreateForm(t, main, photoDesigns); key == spent {
		t.Fatal("conflict form rendered the spent submission key instead of a fresh one")
	}
}

func assertDesignListCard(t *testing.T, main string, design app.Design) {
	t.Helper()
	card := shellElement(t, main, "li")
	assertContains(t, card, ">"+design.Name+"</span>")
	link := shellElement(t, card, "a")
	assertBrowseAttrs(t, link, "a", map[string]string{"href": "/designs/" + design.ID.String(), "aria-label": "Open " + design.Name})
	assertContains(t, link, `>Open</a>`)
}

func assertDesignCreateForm(t *testing.T, main, action string) uuid.UUID {
	t.Helper()
	form := shellElement(t, main, "form")
	assertBrowseAttrs(t, form, "form", map[string]string{"action": action, "method": "post"})
	keyField, nameField := designFormInputs(t, form)
	assertBrowseAttrs(t, keyField, "input", map[string]string{"type": "hidden", "name": "submission_key"})
	value := browseAttrs(t, keyField, "input")["value"]
	key, err := uuid.Parse(value)
	if err != nil || key == uuid.Nil {
		t.Fatalf("create form needs a nonzero submission key, got %q", value)
	}
	assertBrowseAttrs(t, nameField, "input", map[string]string{"id": "design-name", "type": "text", "name": "name", "required": ""})
	assertBrowseClasses(t, nameField, "input", "input", "input-bordered")
	label := shellElement(t, form, "label")
	assertBrowseAttrs(t, label, "label", map[string]string{"for": "design-name"})
	assertContains(t, label, `>Design name</label>`)
	button := shellElement(t, form, "button")
	assertBrowseAttrs(t, button, "button", map[string]string{"type": "submit"})
	assertContains(t, button, `>Create design</button>`)
	return key
}

func designFormInputs(t *testing.T, form string) (key, name string) {
	t.Helper()
	for _, input := range regexp.MustCompile(`<input\s[^>]*>`).FindAllString(form, -1) {
		attrs := browseAttrs(t, input, "input")
		if attrs["name"] == "submission_key" {
			key = input
		}
		if attrs["id"] == "design-name" {
			name = input
		}
	}
	if key == "" || name == "" {
		t.Fatalf("missing create form inputs: %s", form)
	}
	return key, name
}

func TestSavePlacementsRequest(t *testing.T) {
	const valid = `{"placements":[{"light_id":"test","x1":0,"y1":0,"x2":1,"y2":1}]}`
	for _, tc := range []struct {
		name, media, body, reason string
		status                    int
		saveErr                   error
	}{
		{"success", "application/json; charset=utf-8", valid, "", 204, nil},
		{"unexpected error", "application/json", valid, "Internal Server Error\n", 500, errors.New("private database detail")},
		{"unsupported media", "text/plain", valid, "Content-Type application/json", 415, nil},
		{"missing media", "", valid, "Content-Type application/json", 415, nil},
		{"missing array", "application/json", `{}`, "must be an array", 400, nil},
		{"null document", "application/json", `null`, "must be an array", 400, nil},
		{"wrong array type", "application/json", `{"placements":{}}`, "invalid JSON layout", 400, nil},
		{"null placement", "application/json", `{"placements":[null]}`, "requires light_id", 400, nil},
		{"unknown member", "application/json", `{"placements":[{"z":0}]}`, "invalid JSON layout", 400, nil},
		{"duplicate member", "application/json", `{"placements":[],"placements":[]}`, "invalid JSON layout", 400, nil},
		{"invalid Unicode", "application/json", strings.Replace(valid, "test", `\ud800`, 1), "invalid JSON layout", 400, nil},
		{"oversize", "application/json", valid + strings.Repeat(" ", 128), "too large", 413, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID, designID := uuid.New(), uuid.New()
			calls := 0
			svc := placementSaveStub{save: func(_ context.Context, user, design uuid.UUID, layout []app.Placement) error {
				calls++
				if user != userID || design != designID || len(layout) != 1 || layout[0] != (app.Placement{LightID: "test", X2: 1, Y2: 1}) {
					t.Fatalf("unexpected decoded save: %s %s %+v", user, design, layout)
				}
				return tc.saveErr
			}}
			h := handlers.NewDesignHandler(svc, nil)
			protected, req := authedRequest(t, h.SavePlacements, userID, http.MethodPut, "/designs/"+designID.String())
			req.SetPathValue("id", designID.String())
			req.Header.Set("Content-Type", tc.media)
			req.Body = io.NopCloser(strings.NewReader(tc.body))
			w := httptest.NewRecorder()
			middleware.BodyLimit(128)(protected).ServeHTTP(w, req)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.reason) || strings.Contains(w.Body.String(), "private database detail") {
				t.Fatalf("got %d %q, want %d with %q", w.Code, w.Body, tc.status, tc.reason)
			}
			if tc.status == http.StatusNoContent && w.Body.Len() != 0 {
				t.Errorf("204 body = %q, want empty", w.Body)
			}
			wantCalls := 0
			if tc.status == http.StatusNoContent || tc.status == http.StatusInternalServerError {
				wantCalls = 1
			}
			if calls != wantCalls {
				t.Errorf("save calls = %d, want %d", calls, wantCalls)
			}
		})
	}
}

// A user who deleted the last light sends an empty array; it must reach the
// service as a non-nil empty layout, or the service refuses it as invalid.
func TestSavePlacementsEmptyLayout(t *testing.T) {
	userID, designID := uuid.New(), uuid.New()
	calls := 0
	svc := placementSaveStub{save: func(_ context.Context, user, design uuid.UUID, layout []app.Placement) error {
		calls++
		if user != userID || design != designID || layout == nil || len(layout) != 0 {
			t.Fatalf("empty save reached service as %#v, want non-nil empty layout", layout)
		}
		return nil
	}}
	h := handlers.NewDesignHandler(svc, nil)
	protected, req := authedRequest(t, h.SavePlacements, userID, http.MethodPut, "/designs/"+designID.String())
	req.SetPathValue("id", designID.String())
	req.Header.Set("Content-Type", "application/json")
	req.Body = io.NopCloser(strings.NewReader(`{"placements":[]}`))
	w := httptest.NewRecorder()
	protected.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 || calls != 1 {
		t.Fatalf("got %d %q with %d service calls, want 204 empty body and 1 call", w.Code, w.Body, calls)
	}
}
