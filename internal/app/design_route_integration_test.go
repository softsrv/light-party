//go:build integration

package app_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/auth"
	"github.com/softsrv/light-party/internal/db"
	internalhttp "github.com/softsrv/light-party/internal/http"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/internal/storage"
	"github.com/softsrv/light-party/web"
)

const designTestJWTSecret = "integration-test-signing-key"

type designRouteEnv struct {
	pool    *pgxpool.Pool
	queries *db.Queries
	blobs   *storage.LocalDisk
}

func newDesignRouteEnv(t *testing.T) designRouteEnv {
	t.Helper()
	pool := testDB(t)
	blobs, err := storage.NewLocalDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := blobs.Close(); err != nil {
			t.Error(err)
		}
	})
	return designRouteEnv{pool, db.New(pool), blobs}
}

func (e designRouteEnv) router(t *testing.T) http.Handler {
	t.Helper()
	renderer, baseErr, partialErr := handlers.LoadTemplateRenderer(web.FS)
	if baseErr != nil || partialErr != nil {
		t.Fatalf("load production templates: base=%v partials=%v", baseErr, partialErr)
	}
	return internalhttp.NewRouter(t.Context(), internalhttp.RouterConfig{
		Pool:      e.pool,
		UserSvc:   app.NewUserService(e.queries, e.blobs),
		PhotoSvc:  app.NewPhotoService(e.queries, e.blobs, app.PhotoServiceConfig{MaxBytes: 5 << 20, MaxPerUser: 10}),
		DesignSvc: app.NewDesignService(e.queries),
		Renderer:  renderer,
		JWTSecret: designTestJWTSecret,
	})
}

func (e designRouteEnv) user(t *testing.T, verified bool) (uuid.UUID, string) {
	t.Helper()
	id := seedUser(t, t.Context(), e.pool)
	if verified {
		if err := e.queries.SetEmailVerified(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	user, err := e.queries.GetUserByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.IssueAccessToken(id, user.Email, designTestJWTSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return id, token.AccessToken
}

func (e designRouteEnv) photo(t *testing.T, owner uuid.UUID) db.Photo {
	t.Helper()
	photo := seedDesignPhoto(t, t.Context(), e.queries, owner)
	if err := e.blobs.Put(t.Context(), photo.StorageKey, strings.NewReader("jpg")); err != nil {
		t.Fatal(err)
	}
	return photo
}

func designRequest(router http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	}
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if method == http.MethodDelete {
		r.Header.Set("HX-Request", "true")
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func requireDesignResponse(t *testing.T, w *httptest.ResponseRecorder, status int, contains ...string) string {
	t.Helper()
	body := w.Body.String()
	if w.Code != status {
		t.Fatalf("status %d, want %d; body: %s", w.Code, status, body)
	}
	for _, text := range contains {
		if !strings.Contains(body, text) {
			t.Fatalf("response missing %q; body: %s", text, body)
		}
	}
	return body
}

var designKeyInput = regexp.MustCompile(`name="submission_key" value="([^"]+)"`)

func designForm(t *testing.T, html, name string) string {
	t.Helper()
	match := designKeyInput.FindStringSubmatch(html)
	if match == nil {
		t.Fatal("create form missing submission key")
	}
	return url.Values{"name": {name}, "submission_key": {match[1]}}.Encode()
}

func designEditorLocation(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	requireDesignResponse(t, w, http.StatusSeeOther)
	location := w.Header().Get("Location")
	id, ok := strings.CutPrefix(location, "/designs/")
	if !ok || uuid.Validate(id) != nil {
		t.Fatalf("invalid editor location: %q", location)
	}
	return location
}

func (e designRouteEnv) requireDesignCount(t *testing.T, photoID uuid.UUID, want int) {
	t.Helper()
	var count int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM designs WHERE photo_id = $1`, photoID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != want {
		t.Fatalf("persisted design count for %s = %d, want %d", photoID, count, want)
	}
}

func TestIntegration_DesignOwnership(t *testing.T) {
	e := newDesignRouteEnv(t)
	router := e.router(t)
	owner, ownerToken := e.user(t, true)
	_, outsiderToken := e.user(t, true)
	photo := e.photo(t, owner)
	seed := createTestDesign(t, t.Context(), app.NewDesignService(e.queries), photo)
	listPath, editorPath := "/photos/"+photo.ID.String()+"/designs", "/designs/"+seed.ID.String()
	list := requireDesignResponse(t, designRequest(router, http.MethodGet, listPath, ownerToken, ""), http.StatusOK,
		seed.Name, `href="`+editorPath+`"`)
	requireDesignResponse(t, designRequest(router, http.MethodGet, editorPath, ownerToken, ""), http.StatusOK, seed.Name)
	form := designForm(t, list, "New owner design")
	e.requireDesignCount(t, photo.ID, 1)
	for _, req := range []struct{ method, path, body string }{
		{http.MethodGet, listPath, ""}, {http.MethodPost, listPath, form}, {http.MethodGet, editorPath, ""},
	} {
		t.Run(req.method+" "+req.path, func(t *testing.T) {
			w := designRequest(router, req.method, req.path, outsiderToken, req.body)
			body := requireDesignResponse(t, w, http.StatusNotFound)
			if strings.Contains(body, seed.Name) || strings.Contains(body, editorPath) || strings.Contains(w.Header().Get("Location"), editorPath) {
				t.Fatal("not-found response exposed another user's design")
			}
			e.requireDesignCount(t, photo.ID, 1)
		})
	}
	designEditorLocation(t, designRequest(router, http.MethodPost, listPath, ownerToken, form))
	e.requireDesignCount(t, photo.ID, 2)
}

func TestIntegration_DesignPhotoDeletion(t *testing.T) {
	e := newDesignRouteEnv(t)
	router := e.router(t)
	owner, token := e.user(t, true)
	removed, kept := e.photo(t, owner), e.photo(t, owner)
	svc := app.NewDesignService(e.queries)
	first := createTestDesign(t, t.Context(), svc, removed)
	second := createTestDesign(t, t.Context(), svc, removed)
	control := createTestDesign(t, t.Context(), svc, kept)
	photoPath := "/photos/" + removed.ID.String()
	requireDesignResponse(t, designRequest(router, http.MethodGet, "/dashboard", token, ""), http.StatusOK,
		`hx-delete="`+photoPath+`" hx-target="#photo-gallery" hx-swap="outerHTML"`,
		`hx-confirm="Delete this photo? Its designs will be deleted too."`)
	assertExists := func(id uuid.UUID, want bool) {
		t.Helper()
		var exists bool
		if err := e.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM designs WHERE id = $1)`, id).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists != want {
			t.Fatalf("design %s exists = %t, want %t", id, exists, want)
		}
	}
	for _, design := range []app.Design{first, second, control} {
		assertExists(design.ID, true)
	}
	requireDesignResponse(t, designRequest(router, http.MethodDelete, photoPath, token, ""), http.StatusOK)
	assertExists(first.ID, false)
	assertExists(second.ID, false)
	assertExists(control.ID, true)
	requireDesignResponse(t, designRequest(router, http.MethodGet, "/designs/"+first.ID.String(), token, ""), http.StatusNotFound)
}

func TestIntegration_DesignCreateReplay(t *testing.T) {
	e := newDesignRouteEnv(t)
	router := e.router(t)
	owner, token := e.user(t, true)
	photo := e.photo(t, owner)
	listPath := "/photos/" + photo.ID.String() + "/designs"
	list := requireDesignResponse(t, designRequest(router, http.MethodGet, listPath, token, ""), http.StatusOK)
	form := designForm(t, list, "Window lights")
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			<-start
			responses <- designRequest(router, http.MethodPost, listPath, token, form)
		}()
	}
	close(start)
	first, second := <-responses, <-responses
	location := designEditorLocation(t, first)
	if got := designEditorLocation(t, second); got != location {
		t.Fatalf("concurrent create opened %q, want %q", got, location)
	}
	e.requireDesignCount(t, photo.ID, 1)

	fresh := e.router(t)
	if got := designEditorLocation(t, designRequest(fresh, http.MethodPost, listPath, token, form)); got != location {
		t.Fatalf("replay on fresh router opened %q, want %q", got, location)
	}
	e.requireDesignCount(t, photo.ID, 1)
	requireDesignResponse(t, designRequest(fresh, http.MethodGet, location, token, ""), http.StatusOK, "Window lights")
}

// A spent key resubmitted with a different name (a Back-restored form) must
// fail visibly, never open the earlier design as if the new one were created.
func TestIntegration_DesignCreateReusedKey(t *testing.T) {
	e := newDesignRouteEnv(t)
	router := e.router(t)
	owner, token := e.user(t, true)
	photo := e.photo(t, owner)
	listPath := "/photos/" + photo.ID.String() + "/designs"
	listResp := designRequest(router, http.MethodGet, listPath, token, "")
	list := requireDesignResponse(t, listResp, http.StatusOK)
	if got := listResp.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("list Cache-Control = %q, want no-store", got)
	}
	formA := designForm(t, list, "Garage A")
	locationA := designEditorLocation(t, designRequest(router, http.MethodPost, listPath, token, formA))

	formB := designForm(t, list, "Porch B")
	w := designRequest(router, http.MethodPost, listPath, token, formB)
	body := requireDesignResponse(t, w, http.StatusConflict, "already used", "Garage A")
	if loc := w.Header().Get("Location"); loc != "" {
		t.Fatalf("reused key redirected to %q", loc)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("conflict Cache-Control = %q, want no-store", got)
	}
	spentKey := designKeyInput.FindStringSubmatch(list)[1]
	if fresh := designKeyInput.FindStringSubmatch(body); fresh == nil || fresh[1] == spentKey {
		t.Fatal("conflict page must offer a fresh submission key")
	}
	e.requireDesignCount(t, photo.ID, 1)
	var namedA, namedB int
	if err := e.pool.QueryRow(t.Context(),
		`SELECT count(*) FILTER (WHERE name = 'Garage A'), count(*) FILTER (WHERE name = 'Porch B') FROM designs WHERE photo_id = $1`,
		photo.ID).Scan(&namedA, &namedB); err != nil {
		t.Fatal(err)
	}
	if namedA != 1 || namedB != 0 {
		t.Fatalf("designs named A=%d B=%d, want 1 and 0", namedA, namedB)
	}

	// The fresh form on the conflict page creates B.
	locationB := designEditorLocation(t, designRequest(router, http.MethodPost, listPath, token, designForm(t, body, "Porch B")))
	if locationB == locationA {
		t.Fatal("fresh form after conflict reopened design A")
	}
	requireDesignResponse(t, designRequest(router, http.MethodGet, locationB, token, ""), http.StatusOK, "Porch B")
	e.requireDesignCount(t, photo.ID, 2)
}

func TestIntegration_DesignRouteVerification(t *testing.T) {
	e := newDesignRouteEnv(t)
	router := e.router(t)
	owner, token := e.user(t, false)
	photo := e.photo(t, owner)
	seed := createTestDesign(t, t.Context(), app.NewDesignService(e.queries), photo)
	listPath, editorPath := "/photos/"+photo.ID.String()+"/designs", "/designs/"+seed.ID.String()
	form := url.Values{"name": {"New design"}, "submission_key": {uuid.NewString()}}.Encode()
	for _, visitor := range []struct{ name, token, redirect string }{
		{"signed out", "", "/login"}, {"unverified owner", token, "/verify-email"},
	} {
		t.Run(visitor.name, func(t *testing.T) {
			for _, req := range []struct{ method, path, body string }{
				{http.MethodGet, listPath, ""}, {http.MethodPost, listPath, form}, {http.MethodGet, editorPath, ""},
			} {
				t.Run(req.method+" "+req.path, func(t *testing.T) {
					w := designRequest(router, req.method, req.path, visitor.token, req.body)
					body := requireDesignResponse(t, w, http.StatusSeeOther)
					if got := w.Header().Get("Location"); got != visitor.redirect {
						t.Fatalf("redirect = %q, want %q", got, visitor.redirect)
					}
					if strings.Contains(body, seed.Name) || strings.Contains(body, editorPath) || strings.Contains(body, "Designs for this photo") {
						t.Fatal("redirect exposed design content")
					}
				})
			}
			e.requireDesignCount(t, photo.ID, 1)
		})
	}
}

func TestIntegration_DesignInvalidRequests(t *testing.T) {
	e := newDesignRouteEnv(t)
	router := e.router(t)
	owner, token := e.user(t, true)
	photo := e.photo(t, owner)
	listPath := "/photos/" + photo.ID.String() + "/designs"
	form := func(name, key string) string {
		return url.Values{"name": {name}, "submission_key": {key}}.Encode()
	}
	validKey := uuid.NewString()
	validForm := form("Valid name", validKey)
	for _, tc := range []struct {
		name, body, message string
		status              int
	}{
		{"blank name", form(" \t", validKey), "Enter a design name of 1 to 100 characters.", http.StatusBadRequest},
		{"overlong name", form(strings.Repeat("é", 101), validKey), "Enter a design name of 1 to 100 characters.", http.StatusBadRequest},
		{"missing key", "name=Valid+name", "Invalid submission key.", http.StatusBadRequest},
		{"invalid key", form("Valid name", "not-a-uuid"), "Invalid submission key.", http.StatusBadRequest},
		{"zero key", form("Valid name", uuid.Nil.String()), "Invalid submission key.", http.StatusBadRequest},
		{"malformed form", validForm + "&other=%zz", "Invalid design form.", http.StatusBadRequest},
		{"body limit", validForm + "&pad=" + strings.Repeat("x", (1<<20)+1-len(validForm)-len("&pad=")), "Design form is too large.", http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireDesignResponse(t, designRequest(router, http.MethodPost, listPath, token, tc.body), tc.status, tc.message)
			e.requireDesignCount(t, photo.ID, 0)
		})
	}
	for _, req := range []struct{ method, path, body string }{
		{http.MethodGet, "/photos/not-a-uuid/designs", ""}, {http.MethodPost, "/photos/not-a-uuid/designs", validForm},
		{http.MethodGet, "/designs/not-a-uuid", ""},
	} {
		requireDesignResponse(t, designRequest(router, req.method, req.path, token, req.body), http.StatusNotFound)
	}
	e.requireDesignCount(t, photo.ID, 0)
}

func TestIntegration_DesignFlow(t *testing.T) {
	e := newDesignRouteEnv(t)
	router := e.router(t)
	owner, token := e.user(t, true)
	photo := e.photo(t, owner)
	otherPhoto := e.photo(t, owner)
	otherDesign, err := app.NewDesignService(e.queries).Create(t.Context(), owner, otherPhoto.ID, uuid.New(), "Other photo only")
	if err != nil {
		t.Fatal(err)
	}
	photoPath := "/photos/" + photo.ID.String()
	listPath := photoPath + "/designs"
	dashboard := requireDesignResponse(t, designRequest(router, http.MethodGet, "/dashboard", token, ""), http.StatusOK,
		`href="`+listPath+`"`, "Manage designs", "Upload a photo of the outside of your house to plan your holiday lights.")
	if strings.Contains(dashboard, "inside or out") {
		t.Fatal("dashboard still suggests decorating inside")
	}

	getList := func(text ...string) string {
		t.Helper()
		body := requireDesignResponse(t, designRequest(router, http.MethodGet, listPath, token, ""), http.StatusOK, text...)
		if strings.Contains(body, otherDesign.Name) || strings.Contains(body, "/designs/"+otherDesign.ID.String()) {
			t.Fatal("list included a design on another photo")
		}
		return body
	}
	firstList := getList("Designs for this photo", "No designs yet.", `action="`+listPath+`" method="post"`, `name="name"`)
	first := designEditorLocation(t, designRequest(router, http.MethodPost, listPath, token, designForm(t, firstList, "Front roof")))
	requireDesignResponse(t, designRequest(router, http.MethodGet, first, token, ""), http.StatusOK,
		"Front roof", `src="`+photoPath+`"`, `href="`+listPath+`"`, "Back to designs")
	requireDesignResponse(t, designRequest(router, http.MethodGet, photoPath, token, ""), http.StatusOK, "jpg")
	secondList := getList("Front roof", `href="`+first+`"`)
	second := designEditorLocation(t, designRequest(router, http.MethodPost, listPath, token, designForm(t, secondList, "Porch trim")))
	if second == first {
		t.Fatal("fresh form reopened the first design instead of creating another")
	}
	getList("Front roof", "Porch trim", `href="`+first+`"`, `href="`+second+`"`)
	for location, name := range map[string]string{first: "Front roof", second: "Porch trim"} {
		requireDesignResponse(t, designRequest(router, http.MethodGet, location, token, ""), http.StatusOK, name, `src="`+photoPath+`"`)
	}
}
