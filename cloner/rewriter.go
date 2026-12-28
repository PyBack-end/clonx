package cloner

import (
	"fmt"
	"log"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// buildURLMap — Build a map from original URL → local path
func buildURLMap(clone *Clone) map[string]string {
	urlMap := make(map[string]string)

	// CSS files: original href → local path
	for originalPath := range clone.CSSFiles {
		filename := localFilename(originalPath, ".css")
		urlMap[originalPath] = "css/" + filename
	}

	// JS files: original src → local path
	for originalPath := range clone.JSFiles {
		filename := localFilename(originalPath, ".js")
		urlMap[originalPath] = "js/" + filename
	}

	// Images: original src → local path
	for _, img := range clone.Images {
		urlMap[img.OriginalURL] = img.LocalPath
	}

	return urlMap
}

// localFilename — Derive the local filename used when saving a resource
func localFilename(originalPath, fallbackExt string) string {
	// Strip query string and fragment
	cleaned := originalPath
	if idx := strings.IndexAny(cleaned, "?#"); idx >= 0 {
		cleaned = cleaned[:idx]
	}

	// Take the base name
	filename := path.Base(cleaned)
	if filename == "" || filename == "." || filename == "/" {
		filename = "resource" + fallbackExt
	}

	// Ensure the extension is right
	if !strings.HasSuffix(filename, fallbackExt) {
		filename += fallbackExt
	}

	return sanitizeFilename(filename)
}

// rewriteHTML — Rewrite URLs in HTML content to point to local files
func rewriteHTML(html string, clone *Clone) string {
	urlMap := buildURLMap(clone)

	// Rewrite href="..." in <link> tags
	linkRe := regexp.MustCompile(`(<link[^>]*\shref=["'])([^"']+)(["'])`)
	html = linkRe.ReplaceAllStringFunc(html, func(match string) string {
		sub := linkRe.FindStringSubmatch(match)
		if len(sub) < 4 {
			return match
		}
		original := sub[2]
		if local, ok := urlMap[original]; ok {
			return sub[1] + local + sub[3]
		}
		return match
	})

	// Rewrite src="..." in <script> tags
	scriptRe := regexp.MustCompile(`(<script[^>]*\ssrc=["'])([^"']+)(["'])`)
	html = scriptRe.ReplaceAllStringFunc(html, func(match string) string {
		sub := scriptRe.FindStringSubmatch(match)
		if len(sub) < 4 {
			return match
		}
		original := sub[2]
		if local, ok := urlMap[original]; ok {
			return sub[1] + local + sub[3]
		}
		return match
	})

	// Rewrite src="..." in <img> tags
	imgRe := regexp.MustCompile(`(<img[^>]*\ssrc=["'])([^"']+)(["'])`)
	html = imgRe.ReplaceAllStringFunc(html, func(match string) string {
		sub := imgRe.FindStringSubmatch(match)
		if len(sub) < 4 {
			return match
		}
		original := sub[2]
		if local, ok := urlMap[original]; ok {
			return sub[1] + local + sub[3]
		}
		return match
	})

	// Rewrite srcset="..." in <img> and <source> tags
	srcsetRe := regexp.MustCompile(`(<(?:img|source)[^>]*\ssrcset=["'])([^"']+)(["'])`)
	html = srcsetRe.ReplaceAllStringFunc(html, func(match string) string {
		sub := srcsetRe.FindStringSubmatch(match)
		if len(sub) < 4 {
			return match
		}
		srcset := sub[2]
		rewritten := rewriteSrcset(srcset, urlMap)
		return sub[1] + rewritten + sub[3]
	})

	// Rewrite url(...) inside inline <style> tags
	styleRe := regexp.MustCompile(`(<style[^>]*>)([\s\S]*?)(</style>)`)
	html = styleRe.ReplaceAllStringFunc(html, func(match string) string {
		sub := styleRe.FindStringSubmatch(match)
		if len(sub) < 4 {
			return match
		}
		rewritten := rewriteCSSUrls(sub[2], urlMap)
		return sub[1] + rewritten + sub[3]
	})

	return html
}

// rewriteCSSUrls — Rewrite url(...) references in CSS content
func rewriteCSSUrls(css string, urlMap map[string]string) string {
	urlRe := regexp.MustCompile(`url\(\s*["']?([^"')]+)["']?\s*\)`)
	return urlRe.ReplaceAllStringFunc(css, func(match string) string {
		sub := urlRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		original := strings.TrimSpace(sub[1])
		if local, ok := urlMap[original]; ok {
			return `url("` + local + `")`
		}
		return match
	})
}

// rewriteSrcset — Rewrite srcset attribute value
func rewriteSrcset(srcset string, urlMap map[string]string) string {
	parts := strings.Split(srcset, ",")
	var result []string
	for _, part := range parts {
		part = strings.TrimSpace(part)
		fields := strings.Fields(part)
		if len(fields) == 0 {
			continue
		}
		originalURL := fields[0]
		if local, ok := urlMap[originalURL]; ok {
			fields[0] = local
		}
		result = append(result, strings.Join(fields, " "))
	}
	return strings.Join(result, ", ")
}

// resolveURLs — Convert absolute or relative URLs to something the map can match
func resolveURLs(html string, baseURL string) string {
	base, err := url.Parse(baseURL)
	if err != nil {
		return html
	}

	// Match src="..." and href="..." attributes
	attrRe := regexp.MustCompile(`((?:src|href)=["'])([^"']+)(["'])`)

	return attrRe.ReplaceAllStringFunc(html, func(match string) string {
		sub := attrRe.FindStringSubmatch(match)
		if len(sub) < 4 {
			return match
		}
		original := sub[2]

		// Skip data: URLs, mailto:, tel:, javascript:
		if strings.HasPrefix(original, "data:") ||
			strings.HasPrefix(original, "mailto:") ||
			strings.HasPrefix(original, "tel:") ||
			strings.HasPrefix(original, "javascript:") ||
			strings.HasPrefix(original, "#") {
			return match
		}

		// Resolve against base URL
		parsed, err := url.Parse(original)
		if err != nil {
			return match
		}
		resolved := base.ResolveReference(parsed).String()
		return sub[1] + resolved + sub[3]
	})
}

// RewriteClone — Apply path rewriting to a clone in place
func RewriteClone(clone *Clone) error {
	log.Printf("[Rewriter] Rewriting paths in cloned HTML")

	// Step 1: resolve all relative/absolute URLs to fully qualified URLs
	// This makes them match the original URL keys in the map
	html := resolveURLs(clone.HTML, clone.URL)

	// Step 2: rewrite URLs to local paths
	html = rewriteHTML(html, clone)

	// Step 3: rewrite CSS files in place
	for originalPath, cssContent := range clone.CSSFiles {
		rewritten := rewriteCSSUrls(cssContent, buildURLMap(clone))
		clone.CSSFiles[originalPath] = rewritten
	}

	// Step 4: replace the clone HTML with the rewritten version
	clone.HTML = html

	log.Printf("[Rewriter] Path rewriting complete")
	return nil
}

// Suppress unused import warning
var _ = fmt.Sprintf

func sanitizeFilename(name string) string {
	name = strings.Split(name, "?")[0]
	name = strings.Split(name, "#")[0]
	re := regexp.MustCompile(`[^a-zA-Z0-9._-]`)
	return re.ReplaceAllString(name, "_")
}
