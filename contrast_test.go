package main

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"strings"
	"testing"
)

// The colours of the status page must stay readable: text 4.5:1 (7:1 with more contrast), outlines
// and focus rings 3:1.
func TestContrast(t *testing.T) {
	b, err := webFiles.ReadFile("web/tokens.css")
	if err != nil {
		t.Fatal(err)
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(b), "")
	blocks := map[string]map[string][3]float64{}
	for _, m := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		vars := map[string][3]float64{}
		for _, v := range regexp.MustCompile(`--([a-z-]+): (\d+) (\d+) (\d+)`).FindAllStringSubmatch(m[2], -1) {
			var c [3]float64
			fmt.Sscan(strings.Join(v[2:], " "), &c[0], &c[1], &c[2])
			vars[v[1]] = c
		}
		for _, sel := range strings.Split(m[1], ",") {
			blocks[strings.TrimSpace(sel)] = vars
		}
	}
	text := [][2]string{{"main-text", "main-top"}, {"main-text", "main-bottom"}, {"chrome-text", "chrome"}, {"chrome-text", "chrome-hover"}, {"chrome-muted", "chrome"}, {"ink", "well"}}
	for _, fg := range []string{"ink", "ink-muted", "accent-ink", "warn", "err"} {
		text = append(text, [2]string{fg, "bg"}, [2]string{fg, "surface"})
	}
	ui := [][2]string{{"line-strong", "surface"}, {"line-strong", "well"}, {"line-strong", "bg"}, {"accent", "well"}, {"focus", "bg"}, {"focus", "surface"}, {"chrome-focus", "chrome"}, {"chrome-focus", "chrome-hover"}}
	for _, theme := range []string{"day", "night"} {
		for _, more := range []bool{false, true} {
			vars, bar := maps.Clone(blocks["[data-theme='"+theme+"']"]), 4.5
			if more {
				maps.Copy(vars, blocks["[data-theme='"+theme+"'][data-contrast='more']"])
				bar = 7
			}
			check := func(pairs [][2]string, bar float64) {
				for _, p := range pairs {
					a, okA := vars[p[0]]
					b, okB := vars[p[1]]
					if r := contrast(a, b); !okA || !okB || r < bar {
						t.Errorf("%s, more contrast %v: %s on %s is %.2f, needs %.1f", theme, more, p[0], p[1], r, bar)
					}
				}
			}
			check(text, bar)
			check(ui, 3)
		}
	}
	for _, f := range []string{"style.css", "page.html", "help.html", "page.js", "look.js"} {
		b, _ := webFiles.ReadFile("web/" + f)
		if m := regexp.MustCompile(`#[0-9a-fA-F]{6}\b|#[0-9a-fA-F]{3};|rgba?\(\d`).Find(b); m != nil {
			t.Errorf("%s holds the colour %s; colours belong in tokens.css", f, m)
		}
	}
}

func contrast(a, b [3]float64) float64 {
	lum := func(c [3]float64) (l float64) {
		for i, w := range []float64{0.2126, 0.7152, 0.0722} {
			v := c[i] / 255
			if v <= 0.04045 {
				v /= 12.92
			} else {
				v = math.Pow((v+0.055)/1.055, 2.4)
			}
			l += w * v
		}
		return
	}
	x, y := lum(a), lum(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}
