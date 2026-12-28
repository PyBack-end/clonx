package cloner

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/go-rod/rod"
	"golang.org/x/net/html"
)

// ─────────────────────────────────────────────────────────────────
// Design System Extraction
// ─────────────────────────────────────────────────────────────────

// extractDesignSystem — Extract colors, fonts, and design tokens
func extractDesignSystem(clone *Clone) DesignSystem {
	ds := DesignSystem{}

	// Combine all CSS content
	var allCSS strings.Builder
	for _, css := range clone.CSSFiles {
		allCSS.WriteString(css)
		allCSS.WriteString("\n")
	}
	cssText := allCSS.String()

	// ─── Extract colors ─────────────────────────────────────────────
	colorRe := regexp.MustCompile(`#[0-9a-fA-F]{6}\b|#[0-9a-fA-F]{3}\b`)
	colors := colorRe.FindAllString(cssText, -1)

	colorCount := make(map[string]int)
	for _, c := range colors {
		c = strings.ToLower(c)
		if len(c) == 4 {
			// Expand #abc → #aabbcc
			c = "#" + strings.Repeat(string(c[1]), 2) +
				strings.Repeat(string(c[2]), 2) +
				strings.Repeat(string(c[3]), 2)
		}
		colorCount[c]++
	}

	// Sort by frequency
	type colorFreq struct {
		Color string
		Count int
	}
	var sorted []colorFreq
	for c, count := range colorCount {
		sorted = append(sorted, colorFreq{c, count})
	}
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Count > sorted[j].Count
	})

	// Pick the top non-neutral colors
	var brandColors []string
	for _, cf := range sorted {
		if !isNeutralColor(cf.Color) {
			brandColors = append(brandColors, cf.Color)
		}
		if len(brandColors) >= 5 {
			break
		}
	}

	// Assign
	if len(brandColors) > 0 {
		ds.Colors.Primary = brandColors[0]
	} else {
		ds.Colors.Primary = "#0F766E"
	}
	if len(brandColors) > 1 {
		ds.Colors.Secondary = brandColors[1]
	} else {
		ds.Colors.Secondary = "#164E63"
	}
	if len(brandColors) > 2 {
		ds.Colors.Accent = brandColors[2]
	} else {
		ds.Colors.Accent = "#F59E0B"
	}

	// All unique colors (for reference)
	seen := make(map[string]bool)
	for _, cf := range sorted {
		if !seen[cf.Color] {
			seen[cf.Color] = true
			ds.Colors.AllColors = append(ds.Colors.AllColors, cf.Color)
		}
		if len(ds.Colors.AllColors) >= 20 {
			break
		}
	}

	// ─── Extract fonts ──────────────────────────────────────────────
	fontRe := regexp.MustCompile(`font-family\s*:\s*([^;}{]+)`)
	fontMatches := fontRe.FindAllStringSubmatch(cssText, -1)

	fontCount := make(map[string]int)
	for _, m := range fontMatches {
		if len(m) < 2 {
			continue
		}
		family := strings.TrimSpace(m[1])
		family = strings.Trim(family, `"'`)
		family = strings.Split(family, ",")[0]
		family = strings.TrimSpace(family)
		if family != "" && len(family) < 50 {
			fontCount[family]++
		}
	}

	type fontFreq struct {
		Font  string
		Count int
	}
	var fonts []fontFreq
	for f, c := range fontCount {
		fonts = append(fonts, fontFreq{f, c})
	}
	sort.Slice(fonts, func(i, j int) bool {
		return fonts[i].Count > fonts[j].Count
	})

	if len(fonts) > 0 {
		ds.Fonts.Body = fonts[0].Font
	}
	if len(fonts) > 1 {
		ds.Fonts.Headings = fonts[1].Font
	} else if len(fonts) > 0 {
		ds.Fonts.Headings = fonts[0].Font
	}

	if ds.Fonts.Body == "" {
		ds.Fonts.Body = "Inter"
	}
	if ds.Fonts.Headings == "" {
		ds.Fonts.Headings = "Poppins"
	}

	ds.Fonts.GoogleFonts = clone.Fonts

	return ds
}

// isNeutralColor — Returns true for greys, whites, blacks
func isNeutralColor(hex string) bool {
	hex = strings.TrimPrefix(hex, "#")
	if len(hex) != 6 {
		return true
	}

	r, err1 := strconv.ParseInt(hex[0:2], 16, 64)
	g, err2 := strconv.ParseInt(hex[2:4], 16, 64)
	b, err3 := strconv.ParseInt(hex[4:6], 16, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return true
	}

	// Grey if all channels close together
	maxC := max64(r, g, b)
	minC := min64(r, g, b)
	if maxC-minC < 40 {
		return true
	}

	// Near white
	if r > 220 && g > 220 && b > 220 {
		return true
	}

	// Near black
	if r < 40 && g < 40 && b < 40 {
		return true
	}

	return false
}

func max64(a, b, c int64) int64 {
	if a >= b && a >= c {
		return a
	}
	if b >= a && b >= c {
		return b
	}
	return c
}

func min64(a, b, c int64) int64 {
	if a <= b && a <= c {
		return a
	}
	if b <= a && b <= c {
		return b
	}
	return c
}

// ─────────────────────────────────────────────────────────────────
// Structure Identification
// ─────────────────────────────────────────────────────────────────

// identifyStructure — Identify page sections
func identifyStructure(doc *html.Node) []Section {
	var sections []Section

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			tag := n.Data
			class := getAttr(n, "class")
			id := getAttr(n, "id")

			if tag == "section" || tag == "header" || tag == "footer" ||
				strings.Contains(class, "hero") ||
				strings.Contains(class, "about") ||
				strings.Contains(class, "services") ||
				strings.Contains(class, "contact") ||
				strings.Contains(class, "gallery") {

				sectionType := classifySection(tag, class, id)
				if sectionType != "" {
					sections = append(sections, Section{
						Type:    sectionType,
						Title:   findFirstHeading(n),
						Content: getTextContent(n),
					})
				}
			}
		}

		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	// Deduplicate by type
	seen := make(map[string]bool)
	var unique []Section
	for _, s := range sections {
		if !seen[s.Type] {
			seen[s.Type] = true
			unique = append(unique, s)
		}
	}

	return unique
}

func classifySection(tag, class, id string) string {
	lower := strings.ToLower(class + " " + id + " " + tag)

	switch {
	case strings.Contains(lower, "hero") || tag == "header":
		return "hero"
	case strings.Contains(lower, "about"):
		return "about"
	case strings.Contains(lower, "service") || strings.Contains(lower, "what-we-do"):
		return "services"
	case strings.Contains(lower, "gallery") || strings.Contains(lower, "portfolio"):
		return "gallery"
	case strings.Contains(lower, "testimonial") || strings.Contains(lower, "review"):
		return "testimonials"
	case strings.Contains(lower, "contact"):
		return "contact"
	case tag == "footer":
		return "footer"
	}
	return ""
}

func findFirstHeading(n *html.Node) string {
	var heading string
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if heading != "" {
			return
		}
		if node.Type == html.ElementNode && (node.Data == "h1" || node.Data == "h2") {
			heading = getTextContent(node)
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return heading
}

func getTextContent(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			sb.WriteString(node.Data)
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.TrimSpace(sb.String())
}

// ─────────────────────────────────────────────────────────────────
// Computed-style extraction (headless path — more accurate)
// ─────────────────────────────────────────────────────────────────

// Icon font families to ignore when picking text fonts.
var iconFonts = map[string]bool{
	"fontawesome":               true,
	"font awesome 5 free":       true,
	"font awesome 6 free":       true,
	"font awesome 6 brands":     true,
	"font awesome 5 brands":     true,
	"material icons":            true,
	"material symbols outlined": true,
	"glyphicons halflings":      true,
	"ionicons":                  true,
	"icomoon":                   true,
	"slick":                     true,
	"swiper-icons":              true,
	"themify":                   true,
	"dashicons":                 true,
	"woocommerce":               true,
}

func isIconFont(family string) bool {
	f := strings.ToLower(strings.Trim(strings.TrimSpace(family), `"'`))
	if f == "" {
		return true
	}
	if iconFonts[f] {
		return true
	}
	for ic := range iconFonts {
		if strings.HasPrefix(f, ic) {
			return true
		}
	}
	return false
}

// pickTextFont — first non-icon, non-generic family from a computed font-family string.
func pickTextFont(familyList string) string {
	generic := map[string]bool{
		"sans-serif": true, "serif": true, "monospace": true, "cursive": true,
		"fantasy": true, "system-ui": true, "ui-sans-serif": true, "ui-serif": true,
		"ui-monospace": true, "-apple-system": true, "blinkmacsystemfont": true,
		"segoe ui": true, "roboto": false, "helvetica": false, "arial": false,
	}
	parts := strings.Split(familyList, ",")
	for _, p := range parts {
		fam := strings.Trim(strings.TrimSpace(p), `"'`)
		if fam == "" {
			continue
		}
		lower := strings.ToLower(fam)
		if generic[lower] {
			continue
		}
		if isIconFont(lower) {
			continue
		}
		return fam
	}
	return ""
}

// extractComputedDesign — query the live browser for real computed styles.
func extractComputedDesign(page *rod.Page, clone *Clone) DesignSystem {
	ds := DesignSystem{}

	// Body font
	if v, err := page.Eval(`() => getComputedStyle(document.body).fontFamily`); err == nil && v != nil {
		if fam := pickTextFont(v.Value.Str()); fam != "" {
			ds.Fonts.Body = fam
		}
	}

	// Heading font
	if v, err := page.Eval(`() => {
		const h = document.querySelector('h1, h2');
		return h ? getComputedStyle(h).fontFamily : '';
	}`); err == nil && v != nil {
		if fam := pickTextFont(v.Value.Str()); fam != "" {
			ds.Fonts.Headings = fam
		}
	}
	if ds.Fonts.Body == "" {
		ds.Fonts.Body = "Inter"
	}
	if ds.Fonts.Headings == "" {
		ds.Fonts.Headings = ds.Fonts.Body
	}

	// Unified color extraction: CSS vars + rendered DOM elements, weighted.
	type colorCand struct {
		Hex    string `json:"hex"`
		Source string `json:"source"`
		Weight int    `json:"weight"`
	}

	if v, err := page.Eval(`() => {
		const out = [];
		const seen = new Set();
		const push = (val, source, weight) => {
			if (!val) return;
			let s = String(val).trim();
			let hex = '';
			if (/^#[0-9a-f]{6}$/i.test(s)) hex = s.toLowerCase();
			else if (/^#[0-9a-f]{3}$/i.test(s)) {
				hex = '#' + s[1]+s[1] + s[2]+s[2] + s[3]+s[3];
			} else if (s.startsWith('rgb')) {
				const m = s.match(/rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)/);
				if (m) hex = '#' + [m[1],m[2],m[3]].map(n => parseInt(n,10).toString(16).padStart(2,'0')).join('');
			}
			if (!hex || seen.has(hex)) return;
			seen.add(hex);
			out.push({hex: hex, source: source, weight: weight});
		};

		// 1. CSS variables
		for (const sheet of document.styleSheets) {
			try {
				for (const rule of sheet.cssRules || []) {
					if (!rule.style) continue;
					for (const prop of rule.style) {
						if (!prop.startsWith('--')) continue;
						const lname = prop.toLowerCase();
						if (lname.startsWith('--wp-admin')) continue;
						if (lname.startsWith('--wp-block')) continue;
						if (lname.startsWith('--wp-editor')) continue;
						if (lname.startsWith('--qlwapp')) continue;
						if (/^--(gray|slate|zinc|neutral|stone|red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose)-\d+$/.test(lname)) continue;
						const val = rule.style.getPropertyValue(prop).trim();
						let w = 10;
						if (lname.includes('primary') || lname.includes('brand')) w = 60;
						else if (lname.includes('accent')) w = 50;
						else if (lname.includes('secondary')) w = 40;
						else if (lname.includes('button') || lname.includes('link')) w = 40;
						else if (lname === '--wp--preset--color--vivid-red') w = 30;
						else if (lname === '--wp--preset--color--vivid-cyan-blue') w = 28;
						else if (lname === '--wp--preset--color--vivid-green-cyan') w = 26;
						else if (lname === '--wp--preset--color--vivid-purple') w = 24;
						else if (lname.startsWith('--wp--preset--color--vivid-')) w = 20;
						else if (lname.startsWith('--wp--preset--color--')) w = 5;
						push(val, 'cssvar:' + lname, w);
					}
				}
			} catch(e) {}
		}

		// 2. Rendered DOM
		const h1 = document.querySelector('h1');
		if (h1) push(getComputedStyle(h1).color, 'h1', 100);

		const h2 = document.querySelector('h2');
		if (h2) push(getComputedStyle(h2).color, 'h2', 90);

		const btns = document.querySelectorAll('button, .btn, [class*="button"], [class*="cta"], a.button, input[type="submit"]');
		for (const b of btns) {
			const s = getComputedStyle(b);
			if (s.backgroundColor && s.backgroundColor !== 'rgba(0, 0, 0, 0)') {
				push(s.backgroundColor, 'btn:bg', 95);
				break;
			}
		}
		for (const b of btns) {
			const s = getComputedStyle(b);
			if (s.borderColor && s.borderColor !== 'rgb(0, 0, 0)' && s.borderColor.indexOf('0, 0, 0') < 0) {
				push(s.borderColor, 'btn:border', 60);
				break;
			}
		}

		const firstLink = document.querySelector('a[href]:not([href^="#"]):not([href^="mailto"]):not([href^="tel"])');
		if (firstLink) push(getComputedStyle(firstLink).color, 'link', 85);

		const header = document.querySelector('header, .header, [class*="header"]');
		if (header) {
			const bg = getComputedStyle(header).backgroundColor;
			if (bg && bg !== 'rgba(0, 0, 0, 0)' && bg !== 'rgb(255, 255, 255)') {
				push(bg, 'header:bg', 70);
			}
		}

		out.sort((a,b) => b.weight - a.weight);
		return JSON.stringify(out);
	}`); err == nil && v != nil {
		var cands []colorCand
		if jerr := json.Unmarshal([]byte(v.Value.Str()), &cands); jerr == nil {
			for _, c := range cands {
				if isNeutralColor(c.Hex) {
					continue
				}
				if isFallbackHex(c.Hex) {
					continue
				}
				if ds.Colors.Primary == "" {
					ds.Colors.Primary = c.Hex
				} else if ds.Colors.Secondary == "" && c.Hex != ds.Colors.Primary {
					ds.Colors.Secondary = c.Hex
				} else if ds.Colors.Accent == "" && c.Hex != ds.Colors.Primary && c.Hex != ds.Colors.Secondary {
					ds.Colors.Accent = c.Hex
				}
			}
		}
	}

	// Fallbacks
	if ds.Colors.Primary == "" {
		ds.Colors.Primary = "#0F766E"
	}
	if ds.Colors.Secondary == "" {
		ds.Colors.Secondary = "#164E63"
	}
	if ds.Colors.Accent == "" {
		ds.Colors.Accent = "#F59E0B"
	}
	ds.Fonts.GoogleFonts = clone.Fonts
	return ds
}
func isFallbackHex(hex string) bool {
	switch strings.ToLower(hex) {
	case "#0f766e", "#164e63", "#f59e0b":
		return true
	}
	return false
}

func rgbToHex(rgb string) string {
	rgb = strings.TrimSpace(rgb)
	if !strings.HasPrefix(rgb, "rgb") {
		return ""
	}
	start := strings.Index(rgb, "(")
	end := strings.Index(rgb, ")")
	if start < 0 || end < 0 || end <= start+1 {
		return ""
	}
	parts := strings.Split(rgb[start+1:end], ",")
	if len(parts) < 3 {
		return ""
	}
	var r, g, b int
	fmt.Sscanf(strings.TrimSpace(parts[0]), "%d", &r)
	fmt.Sscanf(strings.TrimSpace(parts[1]), "%d", &g)
	fmt.Sscanf(strings.TrimSpace(parts[2]), "%d", &b)
	return fmt.Sprintf("#%02x%02x%02x", r, g, b)
}

func getAttr(n *html.Node, key string) string {
	for _, attr := range n.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}

	return ""
}
