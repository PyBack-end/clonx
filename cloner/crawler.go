package cloner

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	pathpkg "path"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

// CrawlOptions — controls crawl scope
type CrawlOptions struct {
	MaxPages       int           // default 50
	MaxDepth       int           // default 4
	PageTimeout    time.Duration // default 30s
	SameDomainOnly bool          // always true for us
	SPAMode        bool          // force headless rendering for every page
	AutoDetectSPA  bool          // sniff homepage and flip SPAMode if needed
}

// CrawledPage — one page from the crawl
type CrawledPage struct {
	URL            string
	Path           string // relative path e.g. "about/index.html"
	HTML           string
	StatusCode     int
	ContentType    string
	Depth          int
	Rendered       bool              // came from headless Chrome
	RenderedAssets map[string][]byte // pre-fetched asset bodies (only if Rendered)
}

// CrawlResult — everything the crawler found
type CrawlResult struct {
	StartURL   string
	Domain     string
	Pages      map[string]*CrawledPage // url → page
	OrderedURL []string                // insertion order
}

// CrawlSite — BFS same-domain crawl. Returns all pages found.
func CrawlSite(ctx context.Context, startURL string, opts CrawlOptions) (*CrawlResult, error) {
	if opts.MaxPages <= 0 {
		opts.MaxPages = 50
	}
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = 4
	}
	if opts.PageTimeout <= 0 {
		opts.PageTimeout = 30 * time.Second
	}

	if !strings.HasPrefix(startURL, "http") {
		startURL = "https://" + startURL
	}
	start, err := url.Parse(startURL)
	if err != nil {
		return nil, fmt.Errorf("bad start URL: %w", err)
	}

	client := &http.Client{
		Timeout: opts.PageTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return nil
		},
	}

	result := &CrawlResult{
		StartURL: start.String(),
		Domain:   start.Hostname(),
		Pages:    make(map[string]*CrawledPage),
	}

	// Auto-detect SPA: fetch homepage once via plain HTTP.
	// If it looks like an SPA shell, flip into headless mode for the whole crawl.
	if opts.AutoDetectSPA && !opts.SPAMode {
		if probe, _, _, err := fetchRawProbe(client, start.String()); err == nil {
			if LooksLikeSPA(probe) {
				log.Printf("[Crawler] SPA detected on homepage — switching to headless render mode")
				opts.SPAMode = true
				// Chrome is slow (~9s/page). Cap harder to keep crawl bounded.
				if opts.MaxPages > 20 {
					opts.MaxPages = 20
				}
				if opts.MaxDepth > 2 {
					opts.MaxDepth = 2
				}
			}
		}
	}

	type queueItem struct {
		url   string
		depth int
	}
	queue := []queueItem{{url: start.String(), depth: 0}}
	seen := map[string]bool{normalizeURL(start.String()): true}

	for len(queue) > 0 {
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		default:
		}

		if len(result.Pages) >= opts.MaxPages {
			log.Printf("[Crawler] Hit max pages (%d), stopping", opts.MaxPages)
			break
		}

		item := queue[0]
		queue = queue[1:]

		if item.depth > opts.MaxDepth {
			continue
		}

		var page *CrawledPage
		var links []string
		var err error
		if opts.SPAMode {
			page, links, err = fetchAndRender(ctx, item.url, item.depth)
		} else {
			page, links, err = fetchAndParse(ctx, client, item.url, item.depth)
		}
		if err != nil {
			log.Printf("[Crawler] skip %s: %v", item.url, err)
			continue
		}
		if page == nil {
			continue
		}

		page.Path = urlToLocalPath(page.URL, start)
		result.Pages[page.URL] = page
		result.OrderedURL = append(result.OrderedURL, page.URL)

		log.Printf("[Crawler] %d/%d  %s", len(result.Pages), opts.MaxPages, page.URL)

		// Enqueue new internal links
		for _, raw := range links {
			link := resolveURL(item.url, raw)
			normalized := normalizeURL(link)
			if seen[normalized] {
				continue
			}
			u, err := url.Parse(link)
			if err != nil {
				continue
			}
			if u.Hostname() != result.Domain {
				continue
			}
			if !isCrawlableURL(u) {
				continue
			}
			seen[normalized] = true
			queue = append(queue, queueItem{url: link, depth: item.depth + 1})
		}
	}

	return result, nil
}

// fetchAndParse — GET a URL, return the page and every <a href> found.
func fetchAndParse(ctx context.Context, client *http.Client, pageURL string, depth int) (*CrawledPage, []string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", pageURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; clonx/0.1)")

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, nil, fmt.Errorf("status %d", resp.StatusCode)
	}

	ct := resp.Header.Get("Content-Type")
	if !strings.Contains(ct, "text/html") && ct != "" {
		return nil, nil, fmt.Errorf("not HTML: %s", ct)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	htmlStr := string(body)

	page := &CrawledPage{
		URL:         pageURL,
		HTML:        htmlStr,
		StatusCode:  resp.StatusCode,
		ContentType: ct,
		Depth:       depth,
	}

	// Parse for links
	doc, err := html.Parse(strings.NewReader(htmlStr))
	if err != nil {
		return page, nil, nil // still return the page
	}
	var links []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			href := getAttr(n, "href")
			if href != "" {
				links = append(links, href)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	return page, links, nil
}

// normalizeURL — canonical form for dedup (strips fragment, trailing slash variations)
func normalizeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Fragment = ""
	if u.Path == "" {
		u.Path = "/"
	}
	// strip trailing slash for comparison except root
	if u.Path != "/" && strings.HasSuffix(u.Path, "/") {
		u.Path = strings.TrimSuffix(u.Path, "/")
	}
	return u.String()
}

// isCrawlableURL — reject mailto, tel, js, fragments, common junk
func isCrawlableURL(u *url.URL) bool {
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	p := strings.ToLower(u.Path)

	// Skip known noise paths
	for _, junk := range []string{"/cart", "/login", "/register", "/checkout", "/account", "/wp-admin", "/wp-login"} {
		if strings.HasPrefix(p, junk) {
			return false
		}
	}
	// skip common asset extensions
	for _, ext := range []string{
		".jpg", ".jpeg", ".png", ".gif", ".webp", ".svg", ".ico",
		".pdf", ".zip", ".mp4", ".mp3", ".wav", ".css", ".js",
		".woff", ".woff2", ".ttf", ".eot",
	} {
		if strings.HasSuffix(p, ext) {
			return false
		}
	}
	return true
}

// urlToLocalPath — maps a URL to a local file layout.
//
//	https://example.com/          → index.html
//	https://example.com/about     → about/index.html
//	https://example.com/about/us  → about/us/index.html
//	https://example.com/x.html    → x.html
func urlToLocalPath(rawURL string, base *url.URL) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "index.html"
	}

	// Clean from the root so an encoded ".." cannot escape the output directory.
	path := pathpkg.Clean("/" + u.Path)
	if path == "/" {
		return "index.html"
	}

	// If it already ends in .html or .htm, keep as-is
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".htm") {
		return strings.TrimPrefix(path, "/")
	}

	// Otherwise, treat as directory → {path}/index.html
	path = strings.TrimPrefix(path, "/")
	path = strings.TrimSuffix(path, "/")
	return path + "/index.html"
}

// internalOnly — restrict a URL to the base domain
func isSameDomain(rawURL, domain string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return u.Hostname() == domain
}

var _ = regexp.MustCompile // keep regexp import if unused elsewhere
var _ = sync.Mutex{}

// fetchRawProbe — quick GET, returns the body text for SPA detection.
func fetchRawProbe(client *http.Client, rawURL string) (string, int, string, error) {
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return "", 0, "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; clonx/0.1)")
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", resp.StatusCode, resp.Header.Get("Content-Type"), err
	}
	return string(body), resp.StatusCode, resp.Header.Get("Content-Type"), nil
}

// fetchAndRender — render a URL in headless Chrome, return hydrated page
// plus all DOM-referenced asset bodies captured from the browser.
func fetchAndRender(ctx context.Context, pageURL string, depth int) (*CrawledPage, []string, error) {
	rp, err := RenderWithChrome(ctx, pageURL)
	if err != nil {
		return nil, nil, err
	}
	defer rp.Page.Close()

	// Preserve the pre-redirect URL as the canonical page URL for the map.
	canonical := pageURL
	if rp.FinalURL != "" {
		canonical = rp.FinalURL
	}

	page := &CrawledPage{
		URL:            canonical,
		HTML:           rp.HTML,
		StatusCode:     200,
		ContentType:    "text/html",
		Depth:          depth,
		Rendered:       true,
		RenderedAssets: rp.Assets,
	}

	// Extract internal links from rendered DOM
	links := extractLinks(rp.HTML)
	return page, links, nil
}

// extractLinks — pull every <a href> from HTML.
func extractLinks(htmlStr string) []string {
	doc, err := html.Parse(strings.NewReader(htmlStr))
	if err != nil {
		return nil
	}
	var links []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			for _, a := range n.Attr {
				if a.Key == "href" && a.Val != "" {
					links = append(links, a.Val)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return links
}
