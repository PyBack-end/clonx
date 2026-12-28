package cloner

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"github.com/PyBack-end/clonx/browser"
)

// RenderedPage — Result of rendering a URL in headless Chrome
type RenderedPage struct {
	HTML     string            // fully hydrated DOM after JS runs
	FinalURL string            // URL after redirects
	Assets   map[string][]byte // URL → body for every DOM-referenced resource
	Page     *rod.Page         // still-open page for computed-style queries
}

// SPA detection — markers left by major JS frameworks
var spaMarkers = []string{
	"ng-version=",                // Angular
	"__NEXT_DATA__",              // Next.js
	"__NUXT__",                   // Nuxt
	"data-v-app",                 // Vue
	"data-reactroot",             // React (older)
	`<div id="root"`,             // React / CRA (only suspicious if small body)
	`<div id="app"`,              // Vue CLI default
	`<app-root`,                  // Angular default
	"data-svelte",                // Svelte
	`type="module" src="/_next/`, // Next.js assets
	`type="module" src="/_nuxt/`, // Nuxt assets
}

// LooksLikeSPA — heuristic on the RAW HTML (before rendering).
// A site is treated as a SPA if it carries a framework marker AND
// the body content is suspiciously thin.
func LooksLikeSPA(rawHTML string) bool {
	if len(rawHTML) > 200_000 {
		// Big raw pages are almost always server-rendered; not worth the 9s cost.
		return false
	}
	lower := strings.ToLower(rawHTML)
	hasMarker := false
	for _, m := range spaMarkers {
		if strings.Contains(lower, strings.ToLower(m)) {
			hasMarker = true
			break
		}
	}
	if !hasMarker {
		return false
	}
	// SPA markers but rich body → probably SSR, use fast path.
	// Crude "richness" proxy: count <p>, <h1..6>, <img> tags in raw HTML.
	tagCount := strings.Count(lower, "<p ") +
		strings.Count(lower, "<h1") + strings.Count(lower, "<h2") +
		strings.Count(lower, "<h3") + strings.Count(lower, "<img ")
	return tagCount < 15
}

// RenderWithChrome — navigate in headless Chrome, wait for hydration,
// snapshot the DOM, and capture bodies of every DOM-referenced asset.
func RenderWithChrome(ctx context.Context, url string) (*RenderedPage, error) {
	bm := browser.Get()
	page, err := bm.NewPage(ctx)
	if err != nil {
		return nil, fmt.Errorf("browser unavailable: %w", err)
	}
	// Caller owns Close().

	// Intercept responses so we can replay from cache instead of re-fetching.
	type captured struct {
		ct   string
		body []byte
	}
	var mu sync.Mutex
	cache := make(map[string]captured)

	go page.EachEvent(func(e *proto.NetworkResponseReceived) {
		// Only capture things we care about.
		switch e.Type {
		case proto.NetworkResourceTypeStylesheet,
			proto.NetworkResourceTypeImage,
			proto.NetworkResourceTypeFont,
			proto.NetworkResourceTypeScript:
		default:
			return
		}
		// Fetch body from the browser's cache.
		reqID := e.RequestID
		body, err := proto.NetworkGetResponseBody{RequestID: reqID}.Call(page)
		if err != nil || body == nil {
			return
		}
		mu.Lock()
		cache[e.Response.URL] = captured{ct: e.Response.MIMEType, body: []byte(body.Body)}
		mu.Unlock()
	})()

	if err := page.Navigate(url); err != nil {
		page.Close()
		return nil, fmt.Errorf("navigate: %w", err)
	}
	_ = page.WaitLoad()

	// Hydration window: give JS time to finish building the DOM.
	time.Sleep(8 * time.Second)

	// Trigger lazy-load: scroll to bottom, wait, scroll back up.
	_, _ = page.Eval(`() => window.scrollTo(0, document.body.scrollHeight)`)
	time.Sleep(1500 * time.Millisecond)
	_, _ = page.Eval(`() => window.scrollTo(0, 0)`)
	time.Sleep(500 * time.Millisecond)

	html, err := page.HTML()
	if err != nil {
		page.Close()
		return nil, fmt.Errorf("snapshot: %w", err)
	}

	info, _ := page.Info()
	finalURL := url
	if info != nil && info.URL != "" {
		finalURL = info.URL
	}

	mu.Lock()
	assets := make(map[string][]byte, len(cache))
	for k, v := range cache {
		assets[k] = v.body
	}
	mu.Unlock()

	log.Printf("[Render] %s — rendered %d bytes, %d assets cached",
		url, len(html), len(assets))

	return &RenderedPage{
		HTML:     html,
		FinalURL: finalURL,
		Assets:   assets,
		Page:     page,
	}, nil
}

// FetchAsset — returns body for a URL: from cache if present, else via HTTP.
func (r *RenderedPage) FetchAsset(ctx context.Context, url string) ([]byte, error) {
	if body, ok := r.Assets[url]; ok {
		return body, nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; clonx/0.1)")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}
