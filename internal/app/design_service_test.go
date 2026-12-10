package app

import (
	"strings"
	"testing"
)

func TestNormalizeDesignName(t *testing.T) {
	longest := strings.Repeat("屋", MaxDesignNameLength)
	for _, tc := range []struct {
		caseName string
		input    string
		want     string
		wantErr  error
	}{
		{caseName: "trim whitespace", input: "\u2003 Roof line \n", want: "Roof line"},
		{caseName: "maximum counts code points not bytes", input: " " + longest + " ", want: longest},
		{caseName: "over maximum", input: longest + "屋", wantErr: ErrDesignInvalid},
		{caseName: "empty", input: "", wantErr: ErrDesignInvalid},
		{caseName: "blank", input: "\t \u2003\n", wantErr: ErrDesignInvalid},
		{caseName: "invalid UTF-8", input: "Roof\xff", wantErr: ErrDesignInvalid},
		{caseName: "embedded null", input: "Roof\x00line", wantErr: ErrDesignInvalid},
	} {
		t.Run(tc.caseName, func(t *testing.T) {
			got, err := normalizeDesignName(tc.input)
			if got != tc.want || err != tc.wantErr {
				t.Errorf("normalizeDesignName(%q) = (%q, %v), want (%q, %v)", tc.input, got, err, tc.want, tc.wantErr)
			}
		})
	}
}
