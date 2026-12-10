package catalog

import (
	"net/url"
	"strconv"
	"strings"
)

// SearchURL returns an amazon.com search for the light: its style, colour, bulb
// size and strand length in feet. A non-blank tag is added as the Amazon
// Associates tracking id. Every value is URL-escaped; no outside call is made.
func SearchURL(l Light, tag string) string {
	query := strings.Join([]string{
		l.StyleName(), l.ColourName(), l.BulbSizeName(),
		strconv.Itoa(l.LengthFt) + " ft", "christmas lights",
	}, " ")
	v := url.Values{"k": {query}}
	if tag = strings.TrimSpace(tag); tag != "" {
		v.Set("tag", tag)
	}
	return "https://www.amazon.com/s?" + v.Encode()
}
