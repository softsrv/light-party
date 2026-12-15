package users_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/softsrv/light-party/internal/users"
)

func TestNormalizeEmail(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input string
		want  string
	}{
		{"User@Example.COM", "user@example.com"},
		{"  user@example.com  ", "user@example.com"},
		{"UPPER@DOMAIN.ORG", "upper@domain.org"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()
			got := users.NormalizeEmail(tt.input)
			if got != tt.want {
				t.Errorf("NormalizeEmail(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestValidateEmail(t *testing.T) {
	t.Parallel()

	valid := []string{
		"user@example.com",
		"user+tag@example.org",
		"firstname.lastname@company.co.uk",
	}
	for _, email := range valid {
		t.Run("valid: "+email, func(t *testing.T) {
			t.Parallel()
			if err := users.ValidateEmail(email); err != nil {
				t.Errorf("ValidateEmail(%q) unexpected error: %v", email, err)
			}
		})
	}

	invalid := []string{
		"notanemail",
		"@nodomain",
		"missing@",
		"",
	}
	for _, email := range invalid {
		t.Run("invalid: "+email, func(t *testing.T) {
			t.Parallel()
			if err := users.ValidateEmail(email); err == nil {
				t.Errorf("ValidateEmail(%q) expected error, got nil", email)
			}
		})
	}
}

func TestValidatePassword(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		password string
		minLen   int
		wantErr  bool
	}{
		{"valid 8 chars", "password", 8, false},
		{"valid passphrase", "correct horse battery staple", 8, false},
		{"too short", "short", 8, true},
		{"exactly min", "12345678", 8, false},
		{"empty", "", 8, true},
		{"exactly 72 bytes ok", strings.Repeat("a", 72), 8, false},
		{"73 bytes rejected", strings.Repeat("a", 73), 8, true},
		// The minimum counts UTF-16 code units, as a browser's minlength does.
		{"ascii 7 rejected at 8", strings.Repeat("a", 7), 8, true},
		{"ascii 8 accepted at 8", strings.Repeat("a", 8), 8, false},
		{"four two-byte letters (8 bytes, 4 units) rejected at 8", "éééé", 8, true},
		{"eight two-byte letters accepted at 8", strings.Repeat("é", 8), 8, false},
		{"three emoji (6 units) rejected at 8", strings.Repeat("😀", 3), 8, true},
		{"four emoji (8 units) accepted at 8", strings.Repeat("😀", 4), 8, false},
		{"ascii 11 rejected at 12", strings.Repeat("a", 11), 12, true},
		{"ascii 12 accepted at 12", strings.Repeat("a", 12), 12, false},
		{"eight two-byte letters (16 bytes) rejected at 12", strings.Repeat("é", 8), 12, true},
		{"twelve two-byte letters accepted at 12", strings.Repeat("é", 12), 12, false},
		{"five emoji (10 units) rejected at 12", strings.Repeat("😀", 5), 12, true},
		{"six emoji (12 units) accepted at 12", strings.Repeat("😀", 6), 12, false},
		{"three-byte CJK, 12 units accepted at 12", strings.Repeat("漢", 12), 12, false},
		{"three-byte CJK, 11 units rejected at 12", strings.Repeat("漢", 11), 12, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := users.ValidatePassword(tt.password, tt.minLen)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidatePassword(%q, %d) error = %v, wantErr %v", tt.password, tt.minLen, err, tt.wantErr)
			}
		})
	}
}

// browserLength is what a browser's minlength counts: the JavaScript string
// length, one per BMP code point and two (a surrogate pair) per astral one.
// It is written from that rule, independently of the code under test.
func browserLength(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// TestValidatePasswordMinimumMatchesBrowser: for every minimum and every
// password under the 72-byte cap, the server accepts the password's length
// exactly when a browser minlength of the same number would.
func TestValidatePasswordMinimumMatchesBrowser(t *testing.T) {
	t.Parallel()

	pieces := []string{"a", "é", "漢", "😀", "Z", "ß", "𝄞"}
	var passwords []string
	var build func(prefix string, depth int)
	build = func(prefix string, depth int) {
		passwords = append(passwords, prefix)
		if depth == 0 {
			return
		}
		for _, p := range pieces {
			build(prefix+p, depth-1)
		}
	}
	build("", 4)
	for _, p := range pieces {
		for n := 5; n <= 14; n++ {
			passwords = append(passwords, strings.Repeat(p, n))
		}
	}

	for _, minLen := range []int{1, 4, 8, 12, 16} {
		for _, pw := range passwords {
			if len(pw) > 72 {
				continue
			}
			browserOK := browserLength(pw) >= minLen
			err := users.ValidatePassword(pw, minLen)
			if browserOK != (err == nil) {
				t.Errorf("min %d, %q (%d bytes, %d browser units): server err = %v, browser accepts = %v",
					minLen, pw, len(pw), browserLength(pw), err, browserOK)
			}
			if err != nil && !errors.Is(err, users.ErrPasswordTooShort) {
				t.Errorf("min %d, %q: err = %v, want ErrPasswordTooShort", minLen, pw, err)
			}
		}
	}
}
