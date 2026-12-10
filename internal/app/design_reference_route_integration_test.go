//go:build integration

package app_test

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/db"
)

const (
	jsonMedia = "application/json"
	refFeet   = `{"x1":0.125,"y1":0.25,"x2":0.625,"y2":0.25,"length":25,"unit":"ft","photo_w":1200,"photo_h":600}`
	refMetres = `{"x1":0.25,"y1":0.125,"x2":0.25,"y2":0.625,"length":7.62,"unit":"m","photo_w":1200,"photo_h":600}`
	light25   = "c9-warm-white-c9-25ft"
)

var calibratedLayout = []wirePlacement{{light25, 0, 0, 0, 0.50001}, {light25, 0, 0, 1, 0}}

func referenceBody(t *testing.T, layout []wirePlacement, reference string) string {
	t.Helper()
	return strings.TrimSuffix(placementBody(t, layout), "}") + `,"reference":` + reference + "}"
}

func editorFixture(t *testing.T) (designRouteEnv, http.Handler, uuid.UUID, uuid.UUID, string, string) {
	t.Helper()
	e := newDesignRouteEnv(t)
	owner, token := e.user(t, true)
	d := createTestDesign(t, t.Context(), app.NewDesignService(e.queries), e.photo(t, owner))
	return e, e.router(t), owner, d.ID, "/designs/" + d.ID.String(), token
}

func requireJSONValue(t *testing.T, got, want string) {
	t.Helper()
	var a, b any
	if json.Unmarshal([]byte(got), &a) != nil || json.Unmarshal([]byte(want), &b) != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("JSON got %s; want %s", got, want)
	}
}

func editorValue(t *testing.T, body, name string) string {
	t.Helper()
	match := regexp.MustCompile(`\bdata-` + name + `="([^"]*)"`).FindStringSubmatch(body)
	if len(match) != 2 {
		t.Fatalf("missing data-%s in editor", name)
	}
	return html.UnescapeString(match[1])
}

func TestIntegration_DesignReferenceRoundTrip(t *testing.T) {
	e, router, owner, id, path, token := editorFixture(t)
	open := func() string {
		return requireDesignResponse(t, designRequest(router, http.MethodGet, path, token, ""), 200)
	}
	check := func(page, ref, estimates string) {
		t.Helper()
		requireJSONValue(t, editorValue(t, page, "reference"), ref)
		requireJSONValue(t, editorValue(t, page, "estimates"), estimates)
	}
	updatedAt := func() time.Time {
		t.Helper()
		row, err := e.queries.GetDesignForUser(t.Context(), db.GetDesignForUserParams{ID: id, UserID: owner})
		if err != nil {
			t.Fatal(err)
		}
		return row.UpdatedAt.Time
	}
	page := open()
	check(page, "null", "[]")
	if !strings.Contains(page, "Set one reference measurement") {
		t.Fatal("unset calibration lacks instructions")
	}
	save := func(body string) {
		t.Helper()
		requireDesignResponse(t, putLayout(router, path, token, jsonMedia, body), 204)
	}
	save(referenceBody(t, calibratedLayout, refFeet))
	page = open()
	check(page, refFeet, `[{"length":12.5,"unit":"ft","strands":1},{"length":50,"unit":"ft","strands":2}]`)
	_, lightOverlay, hasOverlay := strings.Cut(page, "data-overlay ")
	lightOverlay, _, hasEnd := strings.Cut(lightOverlay, "</svg>")
	if !hasOverlay || !hasEnd || strings.Contains(lightOverlay, "data-reference-line") ||
		!strings.Contains(page, `x1="12.5%" y1="25%" x2="62.5%" y2="25%"`) || !strings.Contains(page, "50 ft · 2 strands") {
		t.Fatal("missing run summary or saved reference line is not in a separate overlay")
	}
	first := updatedAt()
	replacement := referenceBody(t, calibratedLayout, refMetres)
	save(replacement)
	second := updatedAt()
	if !second.After(first) {
		t.Fatal("reference-only save did not update updated_at")
	}
	save(replacement)
	if !updatedAt().Equal(second) {
		t.Fatal("identical full save changed updated_at")
	}
	page = open()
	const metreEstimates = `[{"length":7.62,"unit":"m","strands":1},{"length":30.48,"unit":"m","strands":4}]`
	check(page, refMetres, metreEstimates)
	if strings.Count(page, `<line data-reference-line`) != 1 || !strings.Contains(page, `x1="25%" y1="12.5%" x2="25%" y2="62.5%"`) {
		t.Fatal("replacement did not render exactly one new reference")
	}
	save(placementBody(t, calibratedLayout))
	check(open(), refMetres, metreEstimates)
	save(referenceBody(t, calibratedLayout, "null"))
	page = open()
	check(page, "null", "[]")
	requireJSONValue(t, editorValue(t, page, "layout"), `[{"light_id":"`+light25+`","x1":0,"y1":0,"x2":0,"y2":0.5},{"light_id":"`+light25+`","x1":0,"y1":0,"x2":1,"y2":0}]`)
	if strings.Count(page, "data-placement") != 2 || strings.Contains(page, "30.48 m") || strings.Contains(page, `x1="25%" y1="12.5%"`) {
		t.Fatal("clearing the reference must remove the line and estimates but keep the placements")
	}
}

func TestIntegration_DesignReferenceRejectedSave(t *testing.T) {
	e, router, _, _, path, token := editorFixture(t)
	_, stranger := e.user(t, true)
	initial := referenceBody(t, calibratedLayout, refFeet)
	requireDesignResponse(t, putLayout(router, path, token, jsonMedia, initial), 204)
	read := func() string {
		return requireDesignResponse(t, designRequest(router, http.MethodGet, path, token, ""), 200)
	}
	before := read()
	unchanged := func() {
		t.Helper()
		after := read()
		for _, key := range []string{"layout", "reference", "estimates"} {
			requireJSONValue(t, editorValue(t, after, key), editorValue(t, before, key))
		}
	}
	for _, bad := range []string{
		strings.Replace(refMetres, `"length":7.62`, `"length":0`, 1),
		strings.Replace(refMetres, `"x1":0.25,`, "", 1),
		strings.Replace(refMetres, `"x1":0.25`, `"x1":null`, 1),
		strings.Replace(refMetres, `"photo_w":1200`, `"photo_w":1200.5`, 1),
		strings.Replace(refMetres, `"y2":0.625`, `"y2":0.125`, 1),
	} {
		requireDesignResponse(t, putLayout(router, path, token, jsonMedia, referenceBody(t, []wirePlacement{}, bad)), 400, "invalid reference measurement")
		unchanged()
	}
	requireDesignResponse(t, putLayout(router, path, stranger, jsonMedia, referenceBody(t, []wirePlacement{}, refMetres)), 404)
	foreign := requireDesignResponse(t, designRequest(router, http.MethodGet, path, stranger, ""), 404)
	missing := requireDesignResponse(t, designRequest(router, http.MethodGet, "/designs/"+uuid.NewString(), stranger, ""), 404)
	if foreign != missing || strings.Contains(foreign, "data-reference") {
		t.Fatal("foreign read differs from missing design or reveals calibration")
	}
	unchanged()
}

func postPreview(router http.Handler, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path+"/preview", strings.NewReader(body))
	r.Header.Set("Content-Type", jsonMedia)
	if token != "" {
		r.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func postShoppingList(router http.Handler, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path+"/shopping-list", strings.NewReader(body))
	r.Header.Set("Content-Type", jsonMedia)
	if token != "" {
		r.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

// Claim 1.9 through the production router and PostgreSQL: the owner's draft
// renders the list against the owner's saved reference (the draft omits it, so
// only the owner-scoped read can supply it), the stored design is unchanged,
// and a second verified account gets the same 404 as a missing id with no
// shopping data.
func TestIntegration_DesignShoppingListRoute(t *testing.T) {
	e, router, owner, id, path, token := editorFixture(t)
	_, stranger := e.user(t, true)
	requireDesignResponse(t, putLayout(router, path, token, jsonMedia, referenceBody(t, calibratedLayout[:1], refFeet)), 204)
	stored := func() db.Design {
		t.Helper()
		row, err := e.queries.GetDesignForUser(t.Context(), db.GetDesignForUserParams{ID: id, UserID: owner})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	before := stored()

	// No reference in the draft: the rows exist only if the saved one is read.
	draft := placementBody(t, calibratedLayout)
	got := requireDesignResponse(t, postShoppingList(router, path, token, draft), 200, "data-shopping-list", "Find on Amazon", "www.amazon.com")
	// Two runs of the 25 ft light against refFeet: 12.5 ft (1) + 50 ft (2) = 3 strands, 62.5 ft.
	if !strings.Contains(got, "3 strands · 62.5 ft") || strings.Count(got, "<li data-shopping-row ") != 1 {
		t.Fatalf("owner's list does not total the draft against the saved reference: %s", got)
	}
	after := stored()
	if string(after.Placements) != string(before.Placements) || after.RefLength != before.RefLength || after.RefUnit != before.RefUnit || !after.UpdatedAt.Time.Equal(before.UpdatedAt.Time) {
		t.Fatalf("shopping-list request changed the stored design: before %+v after %+v", before, after)
	}

	foreign := requireDesignResponse(t, postShoppingList(router, path, stranger, draft), 404)
	missing := requireDesignResponse(t, postShoppingList(router, "/designs/"+uuid.NewString(), stranger, draft), 404)
	if foreign != missing {
		t.Fatalf("foreign design answered %q, missing design %q", foreign, missing)
	}
	for _, leak := range []string{"data-shopping", "strand", "amazon", "Find on"} {
		if strings.Contains(foreign, leak) {
			t.Fatalf("foreign request leaked %q: %s", leak, foreign)
		}
	}
	if final := stored(); string(final.Placements) != string(before.Placements) || !final.UpdatedAt.Time.Equal(before.UpdatedAt.Time) {
		t.Fatal("foreign shopping-list request changed the stored design")
	}
}

func TestIntegration_DesignReferencePreview(t *testing.T) {
	e, router, owner, _, path, token := editorFixture(t)
	_, stranger := e.user(t, true)
	requireDesignResponse(t, putLayout(router, path, token, jsonMedia, referenceBody(t, calibratedLayout[:1], refFeet)), 204)
	draft := referenceBody(t, calibratedLayout, refMetres)
	preview := postPreview(router, path, token, draft)
	got := requireDesignResponse(t, preview, 200)
	if preview.Header().Get("Content-Type") != jsonMedia {
		t.Fatal("preview did not return JSON")
	}
	requireJSONValue(t, got, `[{"length":7.62,"unit":"m","strands":1},{"length":30.48,"unit":"m","strands":4}]`)
	open := func() string {
		return requireDesignResponse(t, designRequest(router, http.MethodGet, path, token, ""), 200)
	}
	page := open()
	requireJSONValue(t, editorValue(t, page, "reference"), refFeet)
	requireJSONValue(t, editorValue(t, page, "layout"), `[{"light_id":"`+light25+`","x1":0,"y1":0,"x2":0,"y2":0.5}]`)
	requireDesignResponse(t, putLayout(router, path, token, jsonMedia, draft), 204)
	requireJSONValue(t, editorValue(t, open(), "estimates"), got)

	foreign := requireDesignResponse(t, postPreview(router, path, stranger, draft), 404)
	missing := requireDesignResponse(t, postPreview(router, "/designs/"+uuid.NewString(), token, draft), 404)
	if foreign != missing || strings.Contains(foreign, "strands") {
		t.Fatal("foreign preview differs from missing design or reveals estimates")
	}
	if _, err := e.pool.Exec(t.Context(), `UPDATE users SET email_verified = false WHERE id = $1`, owner); err != nil {
		t.Fatal(err)
	}
	for _, visitor := range []struct{ token, redirect string }{{"", "/login"}, {token, "/verify-email"}} {
		w := postPreview(router, path, visitor.token, draft)
		if body := requireDesignResponse(t, w, 303); w.Header().Get("Location") != visitor.redirect || strings.Contains(body, "strands") {
			t.Fatalf("preview leaked or redirected to %q, want %q", w.Header().Get("Location"), visitor.redirect)
		}
	}
}
