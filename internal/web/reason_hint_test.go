package web

import (
	"regexp"
	"strings"
	"testing"
)

// reasonHintText is the guidance every reason field shows (ACL-171).
const reasonHintText = "escreva só o necessário. não inclua e-mail, telefone, dados de outras pessoas nem informações íntimas. a pessoa pode pedir para ver este texto."

var (
	reasonAreaRE  = regexp.MustCompile(`<textarea[^>]*name="reason"[^>]*>`)
	reasonIDRE    = regexp.MustCompile(`\sid="([^"]+)"`)
	reasonDescrRE = regexp.MustCompile(`aria-describedby="([^"]*)"`)
)

// wantReasonHints checks that every reason textarea in body is described by a
// hint element, with its own id, that holds the guidance text.
func wantReasonHints(t *testing.T, what, body string) {
	t.Helper()
	areas := reasonAreaRE.FindAllString(body, -1)
	if len(areas) == 0 {
		t.Fatalf("%s: no reason textarea in the page", what)
	}
	if got := strings.Count(body, reasonHintText); got != len(areas) {
		t.Errorf("%s: the guidance text appears %d times for %d reason fields", what, got, len(areas))
	}
	for _, area := range areas {
		idm := reasonIDRE.FindStringSubmatch(area)
		dm := reasonDescrRE.FindStringSubmatch(area)
		if idm == nil || dm == nil {
			t.Errorf("%s: reason field without id or aria-describedby: %s", what, area)
			continue
		}
		found := false
		for _, ref := range strings.Fields(dm[1]) {
			if strings.Contains(body, `id="`+ref+`">`+reasonHintText+`</p>`) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: %s names no element holding the guidance (describedby %q)", what, idm[1], dm[1])
		}
	}
}
