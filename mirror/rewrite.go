package mirror

import (
	"bytes"
	"context"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var (
	cssURLRe    = regexp.MustCompile(`url\(\s*(?:"([^"]*)"|'([^']*)'|([^"')\s]+))\s*\)`)
	cssImportRe = regexp.MustCompile(`@import\s+(?:"([^"]+)"|'([^']+)')`)
	// Quoted strings in scripts that end in a known asset extension.
	jsAssetRe = regexp.MustCompile("[\"'`]((?:https?://|\\.{0,2}/)?[\\w@~%./-]+\\.(?:js|mjs|css|json|png|jpe?g|webp|avif|gif|svg|ico|woff2?|ttf|otf|mp4|webm|mp3|glb|gltf|wasm))[\"'`]")
)

// replaceGroup runs fn over the first non-empty capture group of each match.
func replaceGroup(re *regexp.Regexp, s string, fn func(string) string) string {
	var b strings.Builder
	last := 0
	for _, loc := range re.FindAllStringSubmatchIndex(s, -1) {
		for i := 2; i+1 < len(loc); i += 2 {
			if loc[i] < 0 || loc[i] == loc[i+1] {
				continue
			}
			b.WriteString(s[last:loc[i]])
			b.WriteString(fn(s[loc[i]:loc[i+1]]))
			last = loc[i+1]
			break
		}
	}
	b.WriteString(s[last:])
	return b.String()
}

func (m *mirrorer) rewriteCSS(ctx context.Context, base *url.URL, css string) string {
	fn := func(raw string) string { return m.ref(ctx, base, raw, true) }
	return replaceGroup(cssImportRe, replaceGroup(cssURLRe, css, fn), fn)
}

// scanJS queues files named in a script. Scripts are never modified. A name
// may be relative to the script or to the site root, so both are tried.
func (m *mirrorer) scanJS(ctx context.Context, base *url.URL, js string) {
	for _, match := range jsAssetRe.FindAllStringSubmatch(js, -1) {
		r, err := url.Parse(match[1])
		if err != nil {
			continue
		}
		bases := []*url.URL{base}
		if !strings.HasPrefix(match[1], ".") && !strings.HasPrefix(match[1], "/") && !r.IsAbs() {
			bases = append(bases, &url.URL{Scheme: base.Scheme, Host: base.Host, Path: "/"})
		}
		for _, b := range bases {
			u := b.ResolveReference(r)
			if m.sameOrigin(u) {
				m.enqueue(ctx, job{u: u, guess: true})
			}
		}
	}
}

func (m *mirrorer) srcset(ctx context.Context, base *url.URL, value string) string {
	// Candidates are separated by commas followed by space. Some image CDNs put
	// bare commas inside URLs, so split on whitespace first.
	fields := strings.Fields(value)
	for i, f := range fields {
		trimmed := strings.TrimRight(f, ",")
		if isDescriptor(trimmed) {
			continue
		}
		fields[i] = m.ref(ctx, base, trimmed, true) + f[len(trimmed):]
	}
	return strings.Join(fields, " ")
}

var descriptorRe = regexp.MustCompile(`^\d+(\.\d+)?[wx]$`)

func isDescriptor(s string) bool { return descriptorRe.MatchString(s) }

// attribute returns the new value of one HTML attribute.
func (m *mirrorer) attribute(ctx context.Context, base *url.URL, tag string, attrs map[string]string, key, val string) string {
	switch key {
	case "src", "poster", "data-src", "data-poster", "data-bg", "component-url", "renderer-url", "before-hydration-url":
		return m.ref(ctx, base, val, true)
	case "srcset", "imagesrcset", "data-srcset":
		return m.srcset(ctx, base, val)
	case "href", "xlink:href":
		switch tag {
		case "a", "area":
			return m.ref(ctx, base, val, false)
		case "link":
			rel := strings.ToLower(attrs["rel"])
			for _, kind := range []string{"stylesheet", "icon", "preload", "modulepreload", "prefetch", "manifest"} {
				if strings.Contains(rel, kind) {
					return m.ref(ctx, base, val, true)
				}
			}
		case "image", "use":
			return m.ref(ctx, base, val, true)
		}
	case "content":
		switch attrs["property"] + attrs["name"] {
		case "og:image", "twitter:image":
			return m.ref(ctx, base, val, true)
		}
	case "style":
		return m.rewriteCSS(ctx, base, val)
	}
	return val
}

// rewriteHTML edits only the tags that need it and copies everything else
// byte for byte, so that client-side hydration still matches.
func (m *mirrorer) rewriteHTML(ctx context.Context, base *url.URL, body []byte) []byte {
	var out bytes.Buffer
	z := html.NewTokenizer(bytes.NewReader(body))
	inside := ""
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			out.Write(z.Raw())
			return out.Bytes()
		}
		raw := append([]byte(nil), z.Raw()...)
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			if tt == html.StartTagToken && (t.Data == "style" || t.Data == "script") {
				inside = t.Data
			}
			attrs := map[string]string{}
			for _, a := range t.Attr {
				attrs[a.Key] = a.Val
			}
			// A rewritten stylesheet would fail its subresource hash, so hashes
			// are always dropped.
			_, changed := attrs["integrity"]
			for i, a := range t.Attr {
				if v := m.attribute(ctx, base, t.Data, attrs, a.Key, a.Val); v != a.Val {
					t.Attr[i].Val, changed = v, true
				}
			}
			if changed {
				// Rewritten files no longer match their subresource hashes.
				kept := t.Attr[:0]
				for _, a := range t.Attr {
					if a.Key != "integrity" {
						kept = append(kept, a)
					}
				}
				t.Attr = kept
				out.WriteString(t.String())
				continue
			}
		case html.TextToken:
			switch inside {
			case "style":
				out.WriteString(m.rewriteCSS(ctx, base, string(raw)))
				continue
			case "script":
				m.scanJS(ctx, base, string(raw))
			}
		case html.EndTagToken:
			inside = ""
		}
		out.Write(raw)
	}
}
