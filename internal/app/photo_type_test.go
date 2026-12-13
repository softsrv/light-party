package app

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"testing"
)

// withPhotoTypes swaps the one allow-list for the test's duration, so a
// consumer that copied today's JPEG/PNG/WebP values instead of reading it fails.
func withPhotoTypes(t *testing.T, types []photoType) {
	t.Helper()
	saved := allowedPhotoTypes
	allowedPhotoTypes = types
	t.Cleanup(func() { allowedPhotoTypes = saved })
}

func minimalPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// samples holds minimal real bytes per sniffable type, as
// http.DetectContentType recognises them.
func samples(t *testing.T) map[string][]byte {
	return map[string][]byte{
		"image/jpeg": {0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'},
		"image/png":  minimalPNG(t),
		"image/webp": []byte("RIFF\x00\x00\x00\x00WEBPVP8 "),
		"image/gif":  []byte("GIF89a\x01\x00\x01\x00"),
		"text/plain": []byte("hello, not an image"),
	}
}

// TestDetectPhotoType_FollowsAllowList: the sniff+allow-list decision Upload
// makes accepts exactly the listed types, under today's list and a varied one.
func TestDetectPhotoType_FollowsAllowList(t *testing.T) {
	data := samples(t)
	check := func(t *testing.T) {
		t.Helper()
		listed := map[string]photoType{}
		for _, pt := range allowedPhotoTypes {
			listed[pt.contentType] = pt
		}
		for ct, b := range data {
			got, ok := detectPhotoType(b)
			want, isListed := listed[ct]
			if ok != isListed {
				t.Errorf("%s: accepted=%v, listed=%v", ct, ok, isListed)
			}
			if ok && got != want {
				t.Errorf("%s: got entry %+v, want %+v", ct, got, want)
			}
		}
		for ct := range listed {
			if _, ok := data[ct]; !ok {
				t.Errorf("allow-list type %q has no sample bytes: add one", ct)
			}
		}
	}
	t.Run("today", check)
	t.Run("varied", func(t *testing.T) {
		withPhotoTypes(t, []photoType{
			{contentType: "image/gif", ext: ".gif", label: "GIF"},
			{contentType: "image/png", ext: ".png", label: "PNG"},
		})
		check(t)
	})
}

// TestPhotoAllowListTexts_FollowAllowList: the accept value, the label and
// ErrPhotoUnsupported's text all derive from the list, in its order.
func TestPhotoAllowListTexts_FollowAllowList(t *testing.T) {
	s := &PhotoService{}
	cases := []struct {
		name         string
		types        []photoType
		accept, text string
	}{
		{"today", nil, "image/jpeg,image/png,image/webp", "JPEG, PNG, or WebP"},
		{"one", []photoType{{contentType: "image/a", label: "A"}}, "image/a", "A"},
		{"two", []photoType{{contentType: "image/b", label: "B"}, {contentType: "image/a", label: "A"}}, "image/b,image/a", "B or A"},
		{"four", []photoType{{contentType: "x/1", label: "W"}, {contentType: "x/2", label: "X"}, {contentType: "x/3", label: "Y"}, {contentType: "x/4", label: "Z"}}, "x/1,x/2,x/3,x/4", "W, X, Y, or Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.types != nil {
				withPhotoTypes(t, tc.types)
			}
			if got := s.PhotoAccept(); got != tc.accept {
				t.Errorf("PhotoAccept = %q, want %q", got, tc.accept)
			}
			if got := s.PhotoTypesLabel(); got != tc.text {
				t.Errorf("PhotoTypesLabel = %q, want %q", got, tc.text)
			}
			if got, want := ErrPhotoUnsupported.Error(), "photo must be a "+tc.text+" image"; got != want {
				t.Errorf("ErrPhotoUnsupported = %q, want %q", got, want)
			}
			if !errors.Is(ErrPhotoUnsupported, ErrPhotoUnsupported) {
				t.Error("ErrPhotoUnsupported does not match itself")
			}
		})
	}
}
