package handlers

import (
	"errors"
	"strings"
	"testing"

	"github.com/softsrv/light-party/internal/design"
)

func TestDecodeDesignDraftReference(t *testing.T) {
	const ref = `{"x1":0,"y1":0,"x2":0.5,"y2":0.25,"length":7.62,"unit":"m","photo_w":1200,"photo_h":600}`
	for _, tc := range []struct {
		name, reference string
		replace         bool
		want            *design.Reference
		invalid         bool
	}{
		{name: "omit"},
		{name: "clear", reference: "null", replace: true},
		{name: "set", reference: ref, replace: true, want: &design.Reference{
			Segment: design.Segment{X2: 0.5, Y2: 0.25}, Length: 7.62, Unit: "m", PhotoW: 1200, PhotoH: 600,
		}},
		{name: "empty object", reference: `{}`, invalid: true},
		{name: "non-object", reference: `[]`, invalid: true},
		{name: "missing zero coordinate", reference: strings.Replace(ref, `"x1":0,`, "", 1), invalid: true},
		{name: "null coordinate", reference: strings.Replace(ref, `"x1":0`, `"x1":null`, 1), invalid: true},
		{name: "fractional dimensions", reference: strings.Replace(ref, `"photo_w":1200`, `"photo_w":1200.5`, 1), invalid: true},
		{name: "unknown key", reference: strings.Replace(ref, `"photo_w"`, `"width"`, 1), invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"placements":[]`
			if tc.reference != "" {
				body += `,"reference":` + tc.reference
			}
			got, err := decodeDesignDraft([]byte(body + "}"))
			if tc.invalid {
				if !errors.Is(err, design.ErrInvalidReference) {
					t.Fatalf("invalid reference returned %v", err)
				}
				return
			}
			if err != nil || got.Layout == nil || got.ReplaceReference != tc.replace ||
				(got.Reference == nil) != (tc.want == nil) || tc.want != nil && *got.Reference != *tc.want {
				t.Fatalf("decoded %+v (%v), want replace=%v, reference=%+v", got, err, tc.replace, tc.want)
			}
		})
	}
}
