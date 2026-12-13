package app

import (
	"regexp"
	"strings"
	"testing"
)

// The board stays open for hours beside a busy build. A looping animation that repaints (a box-shadow, a gradient,
// a background position, a custom property) keeps the browser painting every frame for as long as it is open: on
// a board of live cards that cost a full core in Safari, taken from the build it showed. Transform and opacity are
// run by the compositor without a repaint, so every looping animation moves only those.
func TestBoardLoopsStayOnTheCompositor(t *testing.T) {
	page := string(boardHTML)
	frames := map[string]string{}
	for _, m := range regexp.MustCompile(`@keyframes\s+([\w-]+)\s*\{`).FindAllStringSubmatchIndex(page, -1) {
		name, depth, i := page[m[2]:m[3]], 1, m[1]
		for ; i < len(page) && depth > 0; i++ {
			switch page[i] {
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		frames[name] = page[m[1] : i-1]
	}
	loops := regexp.MustCompile(`animation:\s*([\w-]+)[^;}]*\binfinite\b`).FindAllStringSubmatch(page, -1)
	if len(loops) == 0 {
		t.Fatal("no looping animation found: the pattern no longer matches board.html")
	}
	prop := regexp.MustCompile(`[{;]\s*(-?-?[a-z][\w-]*)\s*:`)
	for _, l := range loops {
		body, ok := frames[l[1]]
		if !ok {
			t.Errorf("animation %s loops but has no @keyframes", l[1])
			continue
		}
		for _, p := range prop.FindAllStringSubmatch(body, -1) {
			if p[1] != "transform" && p[1] != "opacity" {
				t.Errorf("looping animation %s animates %s: it repaints every frame; move only transform or opacity (%s)",
					l[1], p[1], strings.TrimSpace(l[0]))
			}
		}
	}
}
