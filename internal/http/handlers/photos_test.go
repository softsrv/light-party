package handlers_test

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/http/handlers"
)

type stubPhotoService struct {
	uploaded []byte
	uploadFn func([]byte) error
	photos   map[uuid.UUID]app.Photo // keyed by photo ID
	owner    uuid.UUID
}

// The stub's allow-list differs from the app's, so a handler or template that
// copied today's JPEG/PNG/WebP literals instead of asking the service fails.
const (
	stubPhotoAccept = "image/x-one,image/x-two"
	stubPhotoTypes  = "One or Two"
)

func (s *stubPhotoService) Upload(_ context.Context, _ uuid.UUID, r io.Reader) (app.Photo, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return app.Photo{}, err
	}
	s.uploaded = b
	if s.uploadFn != nil {
		if err := s.uploadFn(b); err != nil {
			return app.Photo{}, err
		}
	}
	return app.Photo{ID: uuid.New()}, nil
}

func (s *stubPhotoService) List(context.Context, uuid.UUID) ([]app.Photo, error) {
	out := []app.Photo{}
	for _, p := range s.photos {
		out = append(out, p)
	}
	return out, nil
}

func (s *stubPhotoService) Open(_ context.Context, userID, photoID uuid.UUID) (app.Photo, io.ReadCloser, error) {
	p, ok := s.photos[photoID]
	if !ok || userID != s.owner {
		return app.Photo{}, nil, app.ErrPhotoNotFound
	}
	return p, io.NopCloser(strings.NewReader("imgbytes")), nil
}

func (s *stubPhotoService) Delete(_ context.Context, userID, photoID uuid.UUID) error {
	if _, ok := s.photos[photoID]; !ok || userID != s.owner {
		return app.ErrPhotoNotFound
	}
	delete(s.photos, photoID)
	return nil
}

func (s *stubPhotoService) MaxBytes() int64 { return 10 << 20 }

func (s *stubPhotoService) PhotoAccept() string { return stubPhotoAccept }

func (s *stubPhotoService) PhotoTypesLabel() string { return stubPhotoTypes }

func multipartBody(t *testing.T, field, filename string, data []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("other", "ignored"); err != nil {
		t.Fatal(err)
	}
	fw, err := mw.CreateFormFile(field, filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

func TestPhotoUpload_StreamsFileToService(t *testing.T) {
	t.Parallel()
	stub := &stubPhotoService{}
	h := handlers.NewPhotoHandler(stub, newTestRenderer(t))

	protected, req := authedRequest(t, h.Upload, uuid.New(), http.MethodPost, "/photos")
	body, ct := multipartBody(t, "photo", "house.jpg", []byte("filecontents"))
	req.Body = io.NopCloser(body)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("HX-Request", "true")
	rr := httptest.NewRecorder()
	protected.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if string(stub.uploaded) != "filecontents" {
		t.Errorf("service received %q", stub.uploaded)
	}
	if got := rr.Body.String(); got != "photos:0 error:" {
		t.Errorf("body = %q", got)
	}
}

func TestPhotoUpload_ErrorsRenderInline(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		field    string
		err      error
		wantCode int
		wantMsg  string
	}{
		{"missing file", "notphoto", nil, http.StatusBadRequest, "Choose a photo"},
		{"unsupported", "photo", app.ErrPhotoUnsupported, http.StatusUnsupportedMediaType, "Photos must be " + stubPhotoTypes + " images."},
		{"too large", "photo", app.ErrPhotoTooLarge, http.StatusRequestEntityTooLarge, "limit is 10 MB"},
		{"limit reached", "photo", app.ErrPhotoLimitReached, http.StatusConflict, "photo limit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stub := &stubPhotoService{uploadFn: func([]byte) error { return tc.err }}
			h := handlers.NewPhotoHandler(stub, newTestRenderer(t))

			protected, req := authedRequest(t, h.Upload, uuid.New(), http.MethodPost, "/photos")
			body, ct := multipartBody(t, tc.field, "x.jpg", []byte("x"))
			req.Body = io.NopCloser(body)
			req.Header.Set("Content-Type", ct)
			rr := httptest.NewRecorder()
			protected.ServeHTTP(rr, req)

			if rr.Code != tc.wantCode {
				t.Errorf("status = %d, want %d", rr.Code, tc.wantCode)
			}
			if !strings.Contains(rr.Body.String(), tc.wantMsg) {
				t.Errorf("body = %q, want it to contain %q", rr.Body.String(), tc.wantMsg)
			}
		})
	}
}

func TestPhotoDashboard_UploadInputFromAllowList(t *testing.T) {
	t.Parallel()
	h := handlers.NewPhotoHandler(&stubPhotoService{}, productionRenderer(t))
	protected, req := authedRequest(t, h.Dashboard, uuid.New(), http.MethodGet, "/dashboard")
	rr := httptest.NewRecorder()
	protected.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	body := rr.Body.String()
	form := shellElement(t, shellElement(t, body, "main"), "form")
	assertBrowseAttrs(t, form, "input", map[string]string{"id": "house-photo", "accept": stubPhotoAccept})
	assertContains(t, shellElement(t, body, "main"), stubPhotoTypes+" up to 10 MB.")
}

// realLabelPhotoService answers the allow-list questions from the real
// *app.PhotoService and everything else from the stub, so the 415 text is
// checked against the label production actually serves.
type realLabelPhotoService struct {
	*stubPhotoService
	real *app.PhotoService
}

func (s realLabelPhotoService) PhotoAccept() string { return s.real.PhotoAccept() }

func (s realLabelPhotoService) PhotoTypesLabel() string { return s.real.PhotoTypesLabel() }

func TestPhotoUpload_UnsupportedShowsAllowedTypes(t *testing.T) {
	t.Parallel()
	unsupported := func([]byte) error { return app.ErrPhotoUnsupported }
	realSvc := app.NewPhotoService(nil, nil, app.PhotoServiceConfig{MaxBytes: 10 << 20})
	cases := []struct {
		name    string
		handler func(t *testing.T) *handlers.PhotoHandler
		label   string
	}{
		{"varied stub list", func(t *testing.T) *handlers.PhotoHandler {
			return handlers.NewPhotoHandler(&stubPhotoService{uploadFn: unsupported}, newTestRenderer(t))
		}, stubPhotoTypes},
		{"real app label", func(t *testing.T) *handlers.PhotoHandler {
			return handlers.NewPhotoHandler(realLabelPhotoService{&stubPhotoService{uploadFn: unsupported}, realSvc}, newTestRenderer(t))
		}, realSvc.PhotoTypesLabel()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := tc.handler(t)
			protected, req := authedRequest(t, h.Upload, uuid.New(), http.MethodPost, "/photos")
			body, ct := multipartBody(t, "photo", "x.gif", []byte("x"))
			req.Body = io.NopCloser(body)
			req.Header.Set("Content-Type", ct)
			rr := httptest.NewRecorder()
			protected.ServeHTTP(rr, req)

			if rr.Code != http.StatusUnsupportedMediaType {
				t.Errorf("status = %d, want 415", rr.Code)
			}
			want := "Photos must be " + tc.label + " images."
			if tc.label == "" || !strings.Contains(rr.Body.String(), want) {
				t.Errorf("body = %q, want it to contain %q", rr.Body.String(), want)
			}
		})
	}
}

func TestPhotoServe_OwnerOnly(t *testing.T) {
	t.Parallel()
	owner := uuid.New()
	photoID := uuid.New()
	stub := &stubPhotoService{
		owner:  owner,
		photos: map[uuid.UUID]app.Photo{photoID: {ID: photoID, ContentType: "image/jpeg", SizeBytes: 8}},
	}
	h := handlers.NewPhotoHandler(stub, newTestRenderer(t))

	serve := func(userID uuid.UUID, id string) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /photos/{id}", h.Serve)
		protected, req := authedRequest(t, mux.ServeHTTP, userID, http.MethodGet, "/photos/"+id)
		rr := httptest.NewRecorder()
		protected.ServeHTTP(rr, req)
		return rr
	}

	rr := serve(owner, photoID.String())
	if rr.Code != http.StatusOK {
		t.Fatalf("owner: status = %d, want 200", rr.Code)
	}
	if rr.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("Content-Type = %q", rr.Header().Get("Content-Type"))
	}
	if got := rr.Header().Get("Content-Length"); got != "8" {
		t.Errorf("Content-Length = %q, want 8", got)
	}
	if !strings.HasPrefix(rr.Header().Get("Cache-Control"), "private") {
		t.Errorf("Cache-Control = %q, want private", rr.Header().Get("Cache-Control"))
	}
	if rr.Body.String() != "imgbytes" {
		t.Errorf("body = %q", rr.Body.String())
	}

	if rr := serve(uuid.New(), photoID.String()); rr.Code != http.StatusNotFound {
		t.Errorf("other user: status = %d, want 404", rr.Code)
	}
	if rr := serve(owner, "not-a-uuid"); rr.Code != http.StatusNotFound {
		t.Errorf("bad id: status = %d, want 404", rr.Code)
	}
}

func TestPhotoDelete_OwnerOnly(t *testing.T) {
	t.Parallel()
	owner := uuid.New()
	photoID := uuid.New()
	stub := &stubPhotoService{owner: owner, photos: map[uuid.UUID]app.Photo{photoID: {ID: photoID}}}
	h := handlers.NewPhotoHandler(stub, newTestRenderer(t))

	del := func(userID uuid.UUID) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		mux.HandleFunc("DELETE /photos/{id}", h.Delete)
		protected, req := authedRequest(t, mux.ServeHTTP, userID, http.MethodDelete, "/photos/"+photoID.String())
		req.Header.Set("HX-Request", "true")
		rr := httptest.NewRecorder()
		protected.ServeHTTP(rr, req)
		return rr
	}

	if rr := del(uuid.New()); rr.Code != http.StatusNotFound {
		t.Errorf("other user: status = %d, want 404", rr.Code)
	}
	rr := del(owner)
	if rr.Code != http.StatusOK || rr.Body.String() != "photos:0 error:" {
		t.Errorf("owner: status = %d body = %q", rr.Code, rr.Body.String())
	}
}
