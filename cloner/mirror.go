package cloner

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type MirrorOptions struct {
	MaxPages     int
	MaxDepth     int
	Workers      int
	PageTimeout  time.Duration
	AssetTimeout time.Duration
}

type MirrorResult struct {
	BusinessName string         `json:"business_name"`
	StartURL     string         `json:"start_url"`
	Domain       string         `json:"domain"`
	RootDir      string         `json:"root_dir"`
	PageCount    int            `json:"page_count"`
	AssetCount   int            `json:"asset_count"`
	AssetsOK     int            `json:"assets_ok"`
	TotalBytes   int64          `json:"total_bytes"`
	BuiltAt      time.Time      `json:"built_at"`
	Pages        []PageInfo     `json:"pages"`
	Failures     []string       `json:"failures,omitempty"`
	FailedAssets []AssetFailure `json:"failed_assets,omitempty"`
}

type AssetFailure struct {
	URL    string `json:"url"`
	Reason string `json:"reason"`
}

type PageInfo struct {
	URL        string `json:"url"`
	LocalPath  string `json:"local_path"`
	Bytes      int    `json:"bytes"`
	AssetCount int    `json:"asset_count"`
}

type assetRef struct {
	OriginalURL string
	LocalPath   string
	ContentType string
}

type rawRef struct {
	OriginalURL string
	ExtHint     string
}

var (
	assetAttrRe   = regexp.MustCompile(`(?i)(?:src|href)\s*=\s*["']([^"']+)["']`)
	srcsetRe      = regexp.MustCompile(`(?i)srcset\s*=\s*["']([^"']+)["']`)
	cssURLRe      = regexp.MustCompile(`(?i)url\(\s*["']?([^"')]+)["']?\s*\)`)
	metaContentRe = regexp.MustCompile(`(?i)<meta[^>]*\scontent\s*=\s*["']([^"']+)["']`)
	metaRewriteRe = regexp.MustCompile(`(?i)(<meta[^>]*\scontent\s*=\s*["'])([^"']+)(["'])`)
	cspRe         = regexp.MustCompile(`(?i)<meta\s+http-equiv\s*=\s*["']Content-Security-Policy["'][^>]*>\s*`)
)

func (c *Cloner) MirrorSite(ctx context.Context, businessName, startURL string, opts MirrorOptions) (*MirrorResult, error) {
	if opts.MaxPages <= 0 {
		opts.MaxPages = 50
	}
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = 4
	}
	if opts.Workers <= 0 {
		opts.Workers = 5
	}
	if opts.PageTimeout <= 0 {
		opts.PageTimeout = 30 * time.Second
	}
	if opts.AssetTimeout <= 0 {
		opts.AssetTimeout = 30 * time.Second
	}

	start := time.Now()
	slug := slugify(businessName)
	rootDir := filepath.Join(c.baseDir, slug, "mirror")
	assetsDir := filepath.Join(rootDir, "assets")

	if err := os.MkdirAll(assetsDir, 0755); err != nil {
		return nil, fmt.Errorf("mkdir root: %w", err)
	}

	log.Printf("[Mirror] Crawling %s (max %d pages)", startURL, opts.MaxPages)
	crawl, err := CrawlSite(ctx, startURL, CrawlOptions{
		MaxPages:      opts.MaxPages,
		MaxDepth:      opts.MaxDepth,
		PageTimeout:   opts.PageTimeout,
		AutoDetectSPA: true,
	})
	if err != nil && (crawl == nil || len(crawl.Pages) == 0) {
		return nil, fmt.Errorf("crawl produced nothing: %w", err)
	}
	log.Printf("[Mirror] Crawled %d pages", len(crawl.Pages))

	assetMap := make(map[string]*assetRef)
	preloaded := make(map[string][]byte) // URL → body (from Chrome cache)

	// Seed from any pages that came back from headless rendering
	for _, pageURL := range crawl.OrderedURL {
		page := crawl.Pages[pageURL]
		if page.RenderedAssets != nil {
			for u, body := range page.RenderedAssets {
				preloaded[u] = body
			}
		}
	}

	// Now collect asset refs from the (possibly rendered) HTML
	for _, pageURL := range crawl.OrderedURL {
		page := crawl.Pages[pageURL]
		refs := collectAssetRefs(page.HTML, pageURL)
		for _, r := range refs {
			if _, exists := assetMap[r.OriginalURL]; exists {
				continue
			}
			assetMap[r.OriginalURL] = &assetRef{
				OriginalURL: r.OriginalURL,
				LocalPath:   "assets/" + assetHash(r.OriginalURL, r.ExtHint),
			}
		}
	}
	log.Printf("[Mirror] Found %d unique assets (%d preloaded from Chrome)", len(assetMap), len(preloaded))

	client := &http.Client{Timeout: opts.AssetTimeout}
	assetURLs := make([]*assetRef, 0, len(assetMap))
	for _, r := range assetMap {
		assetURLs = append(assetURLs, r)
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, opts.Workers)
	var assetBytes int64
	var assetMu sync.Mutex
	var failed []AssetFailure
	var okCount int

	for _, ref := range assetURLs {
		select {
		case <-ctx.Done():
			break
		default:
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(r *assetRef) {
			defer wg.Done()
			defer func() { <-sem }()

			// Fast path: bytes already in memory from headless render
			if body, ok := preloaded[r.OriginalURL]; ok {
				dest := filepath.Join(rootDir, r.LocalPath)
				if err := os.MkdirAll(filepath.Dir(dest), 0755); err == nil {
					if err := os.WriteFile(dest, body, 0644); err == nil {
						assetMu.Lock()
						assetBytes += int64(len(body))
						okCount++
						assetMu.Unlock()
						return
					}
				}
			}

			body, err := fetchAssetBytes(ctx, client, r.OriginalURL)
			if err != nil {
				assetMu.Lock()
				failed = append(failed, AssetFailure{URL: r.OriginalURL, Reason: err.Error()})
				assetMu.Unlock()
				return
			}
			dest := filepath.Join(rootDir, r.LocalPath)
			if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
				assetMu.Lock()
				failed = append(failed, AssetFailure{URL: r.OriginalURL, Reason: "mkdir: " + err.Error()})
				assetMu.Unlock()
				return
			}
			if err := os.WriteFile(dest, body, 0644); err != nil {
				assetMu.Lock()
				failed = append(failed, AssetFailure{URL: r.OriginalURL, Reason: "write: " + err.Error()})
				assetMu.Unlock()
				return
			}
			assetMu.Lock()
			assetBytes += int64(len(body))
			okCount++
			assetMu.Unlock()
		}(ref)
	}
	wg.Wait()
	log.Printf("[Mirror] Assets: %d ok, %d failed (%.1f MB)", okCount, len(failed), float64(assetBytes)/1e6)
	for _, f := range failed {
		log.Printf("[Mirror]   x %s - %s", f.URL, f.Reason)
	}

	pageByURL := make(map[string]string)
	for _, u := range crawl.OrderedURL {
		pageByURL[u] = crawl.Pages[u].Path
	}

	result := &MirrorResult{
		BusinessName: businessName,
		StartURL:     startURL,
		Domain:       crawl.Domain,
		RootDir:      rootDir,
		BuiltAt:      time.Now(),
	}

	for _, pageURL := range crawl.OrderedURL {
		page := crawl.Pages[pageURL]
		rewritten := rewriteMultiPageHTML(page.HTML, pageURL, pageByURL, assetMap)
		rewritten = cspRe.ReplaceAllString(rewritten, "")

		dest := filepath.Join(rootDir, page.Path)
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			result.Failures = append(result.Failures, fmt.Sprintf("%s: mkdir: %v", pageURL, err))
			continue
		}
		if err := os.WriteFile(dest, []byte(rewritten), 0644); err != nil {
			result.Failures = append(result.Failures, fmt.Sprintf("%s: write: %v", pageURL, err))
			continue
		}
		result.Pages = append(result.Pages, PageInfo{
			URL:       pageURL,
			LocalPath: page.Path,
			Bytes:     len(rewritten),
		})
	}

	result.PageCount = len(result.Pages)
	result.AssetCount = len(assetMap)
	result.AssetsOK = okCount
	result.TotalBytes = assetBytes
	result.FailedAssets = failed

	var ds DesignSystem
	headlessOK := false
	if tokens, herr := extractDesignSystemHeadless(ctx, crawl.StartURL); herr == nil {
		ds = tokens
		headlessOK = true
	} else {
		log.Printf("[Mirror] Headless design extraction failed: %v - using regex fallback", herr)
		if home, ok := crawl.Pages[crawl.StartURL]; ok {
			ds = extractDesignSystemFromHTML(home.HTML)
		}
	}
	dsData, _ := json.MarshalIndent(ds, "", "  ")
	os.WriteFile(filepath.Join(rootDir, "design-system.json"), dsData, 0644)
	if headlessOK {
		log.Printf("[Mirror] Design tokens: primary=%s secondary=%s accent=%s body=%s headings=%s",
			ds.Colors.Primary, ds.Colors.Secondary, ds.Colors.Accent, ds.Fonts.Body, ds.Fonts.Headings)
	}

	metaData, _ := json.MarshalIndent(result, "", "  ")
	os.WriteFile(filepath.Join(rootDir, "meta.json"), metaData, 0644)

	log.Printf("[Mirror] OK %s - %d pages, %d/%d assets (%.1f MB) in %s",
		slug, result.PageCount, result.AssetsOK, result.AssetCount,
		float64(result.TotalBytes)/1e6, time.Since(start))
	return result, nil
}

func collectAssetRefs(htmlStr, pageURL string) []rawRef {
	seen := map[string]bool{}
	var refs []rawRef

	pageHostRaw := ""
	if u, err := url.Parse(pageURL); err == nil {
		pageHostRaw = u.Hostname()
	}
	pageHost := strings.TrimPrefix(strings.ToLower(pageHostRaw), "www.")

	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || seen[raw] {
			return
		}
		if strings.HasPrefix(raw, "data:") || strings.HasPrefix(raw, "#") ||
			strings.HasPrefix(raw, "javascript:") || strings.HasPrefix(raw, "mailto:") ||
			strings.HasPrefix(raw, "tel:") {
			return
		}
		abs := resolveURL(pageURL, raw)
		u, err := url.Parse(abs)
		if err != nil {
			return
		}
		rawHost := strings.ToLower(u.Hostname())
		rawHostNoWWW := strings.TrimPrefix(rawHost, "www.")
		if rawHostNoWWW != pageHost {
			return
		}
		if rawHost != strings.ToLower(pageHostRaw) {
			u.Host = pageHostRaw
			abs = u.String()
		}
		ext := extFromURL(abs)
		if isPageExt(ext) {
			return
		}
		if ext == "" {
			return
		}
		seen[raw] = true
		refs = append(refs, rawRef{OriginalURL: abs, ExtHint: ext})
	}

	for _, m := range assetAttrRe.FindAllStringSubmatch(htmlStr, -1) {
		if len(m) >= 2 {
			add(m[1])
		}
	}
	for _, m := range srcsetRe.FindAllStringSubmatch(htmlStr, -1) {
		if len(m) < 2 {
			continue
		}
		for _, piece := range strings.Split(m[1], ",") {
			fields := strings.Fields(strings.TrimSpace(piece))
			if len(fields) > 0 {
				add(fields[0])
			}
		}
	}
	for _, m := range cssURLRe.FindAllStringSubmatch(htmlStr, -1) {
		if len(m) >= 2 {
			add(m[1])
		}
	}
	for _, m := range metaContentRe.FindAllStringSubmatch(htmlStr, -1) {
		if len(m) >= 2 {
			add(m[1])
		}
	}
	return refs
}

func extFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	p := strings.ToLower(u.Path)
	base := p
	if idx := strings.LastIndex(p, "/"); idx >= 0 {
		base = p[idx+1:]
	}
	idx := strings.LastIndex(base, ".")
	if idx < 0 {
		return ""
	}
	return base[idx:]
}

func rewriteMultiPageHTML(htmlStr, pageURL string, pageByURL map[string]string, assetMap map[string]*assetRef) string {
	currentPath := pageByURL[pageURL]
	currentDir := filepath.Dir(currentPath)

	linkMap := map[string]string{}
	for u, p := range pageByURL {
		linkMap[normalizeURL(u)] = p
	}

	rel := func(target string) string {
		r, err := filepath.Rel(currentDir, target)
		if err != nil {
			return target
		}
		if r == "" {
			return "./"
		}
		if !strings.HasPrefix(r, ".") {
			r = "./" + r
		}
		return r
	}

	out := assetAttrRe.ReplaceAllStringFunc(htmlStr, func(match string) string {
		sub := assetAttrRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		raw := sub[1]
		abs := resolveURL(pageURL, raw)
		if localPage, ok := linkMap[normalizeURL(abs)]; ok {
			return strings.Replace(match, raw, rel(localPage), 1)
		}
		if ref, ok := assetMap[abs]; ok {
			return strings.Replace(match, raw, rel(ref.LocalPath), 1)
		}
		return match
	})

	out = metaRewriteRe.ReplaceAllStringFunc(out, func(match string) string {
		sub := metaRewriteRe.FindStringSubmatch(match)
		if len(sub) < 4 {
			return match
		}
		raw := sub[2]
		abs := resolveURL(pageURL, raw)
		if ref, ok := assetMap[abs]; ok {
			return sub[1] + rel(ref.LocalPath) + sub[3]
		}
		return match
	})

	out = srcsetRe.ReplaceAllStringFunc(out, func(match string) string {
		sub := srcsetRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		pieces := strings.Split(sub[1], ",")
		var rebuilt []string
		for _, piece := range pieces {
			fields := strings.Fields(strings.TrimSpace(piece))
			if len(fields) == 0 {
				continue
			}
			abs := resolveURL(pageURL, fields[0])
			if ref, ok := assetMap[abs]; ok {
				fields[0] = rel(ref.LocalPath)
			}
			rebuilt = append(rebuilt, strings.Join(fields, " "))
		}
		return strings.Replace(match, sub[1], strings.Join(rebuilt, ", "), 1)
	})

	out = cssURLRe.ReplaceAllStringFunc(out, func(match string) string {
		sub := cssURLRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		abs := resolveURL(pageURL, sub[1])
		if ref, ok := assetMap[abs]; ok {
			return `url("` + rel(ref.LocalPath) + `")`
		}
		return match
	})

	return out
}

func extractDesignSystemFromHTML(htmlStr string) DesignSystem {
	ds := DesignSystem{}
	colorRe := regexp.MustCompile(`#[0-9a-fA-F]{6}\b`)
	colors := colorRe.FindAllString(htmlStr, -1)
	seen := map[string]bool{}
	for _, c := range colors {
		lc := strings.ToLower(c)
		if seen[lc] || isNeutralColor(lc) {
			continue
		}
		seen[lc] = true
		ds.Colors.AllColors = append(ds.Colors.AllColors, lc)
		if len(ds.Colors.AllColors) >= 20 {
			break
		}
	}
	if len(ds.Colors.AllColors) > 0 {
		ds.Colors.Primary = ds.Colors.AllColors[0]
	}
	return ds
}

func fetchAssetBytes(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; clonx/0.1)")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func isPageExt(ext string) bool {
	switch ext {
	case ".css", ".js", ".json", ".xml", ".txt", ".svg", ".png", ".jpg", ".jpeg",
		".gif", ".webp", ".ico", ".woff", ".woff2", ".ttf", ".eot",
		".mp4", ".mp3", ".pdf", ".zip":
		return false
	}
	return true
}

func assetHash(rawURL, ext string) string {
	h := sha1.Sum([]byte(rawURL))
	short := hex.EncodeToString(h[:8])
	if ext == "" {
		ext = ".bin"
	}
	return short + ext
}

func extractDesignSystemHeadless(ctx context.Context, rawURL string) (DesignSystem, error) {
	rp, err := RenderWithChrome(ctx, rawURL)
	if err != nil {
		return DesignSystem{}, err
	}
	defer rp.Page.Close()
	dummy := &Clone{}
	return extractComputedDesign(rp.Page, dummy), nil
}
