// Package mirror copies a static or server-rendered website to disk, keeping
// the original URL paths so that relative and root-relative references,
// including dynamic imports inside JavaScript, keep working.
package mirror

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	maxFileBytes = 100 << 20
	// externalDir holds files that came from other hosts, such as CDNs and fonts.
	externalDir = "_ext"
)

// Options controls the size and speed of a mirror.
type Options struct {
	MaxPages int
	MaxFiles int
	Workers  int
	// PublicOnly refuses connections to loopback, private and link-local
	// addresses. Set it when the URL comes from an untrusted caller.
	PublicOnly bool
}

// Result summarises a finished mirror.
type Result struct {
	Pages    int
	Assets   int
	Failures []string
}

type job struct {
	u     *url.URL
	page  bool
	guess bool // found inside JavaScript, so a 404 is expected and not reported
}

type mirrorer struct {
	origin *url.URL
	out    string
	opts   Options
	client *http.Client

	mu    sync.Mutex
	wg    sync.WaitGroup
	sem   chan struct{}
	seen  map[string]bool
	pages int
	files int
	res   Result
}

// Mirror copies the site at start into the out directory.
func Mirror(ctx context.Context, start, out string, opts Options) (*Result, error) {
	u, err := url.Parse(start)
	if err != nil {
		return nil, err
	}
	if u.Path == "" {
		u.Path = "/"
	}
	if opts.MaxPages <= 0 {
		opts.MaxPages = 200
	}
	if opts.MaxFiles <= 0 {
		opts.MaxFiles = 5000
	}
	if opts.Workers <= 0 {
		opts.Workers = 8
	}
	m := &mirrorer{
		origin: u,
		out:    out,
		opts:   opts,
		client: &http.Client{Timeout: 60 * time.Second},
		sem:    make(chan struct{}, opts.Workers),
		seen:   map[string]bool{},
	}

	if opts.PublicOnly {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.Proxy = nil // a proxy would hide the destination from the check
		t.DialContext = publicDial()
		m.client.Transport = t
	}

	// Fetch the start page first: a redirect (for example to www) changes the origin.
	body, ctype, final, err := m.fetch(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", u, err)
	}
	m.origin = final
	m.seen[key(u)], m.seen[key(final)] = true, true
	m.pages = 1
	if err := m.store(ctx, job{u: final, page: true}, body, ctype); err != nil {
		return nil, err
	}
	m.wg.Wait()
	return &m.res, ctx.Err()
}

func key(u *url.URL) string {
	k := *u
	k.Fragment = ""
	if k.Path == "" {
		k.Path = "/"
	}
	return k.String()
}

func (m *mirrorer) sameOrigin(u *url.URL) bool {
	return strings.EqualFold(u.Host, m.origin.Host)
}

// isPage reports whether a same-origin link looks like an HTML document.
func isPage(u *url.URL) bool {
	switch strings.ToLower(path.Ext(u.Path)) {
	case "", ".html", ".htm":
		return true
	}
	return false
}

// localPath is the slash-separated location of a URL inside the mirror.
func (m *mirrorer) localPath(u *url.URL, page bool) string {
	p := path.Clean("/" + u.Path) // cleaning from the root stops ".." escapes
	ext := strings.ToLower(path.Ext(p))
	if page && ext != ".html" && ext != ".htm" {
		p = path.Join(p, "index.html")
	} else if p == "/" {
		p = "/index"
	}
	if u.RawQuery != "" {
		sum := sha1.Sum([]byte(u.RawQuery))
		e := path.Ext(p)
		p = strings.TrimSuffix(p, e) + "." + hex.EncodeToString(sum[:4]) + e
	}
	if !m.sameOrigin(u) {
		p = path.Join("/", externalDir, strings.ReplaceAll(u.Host, ":", "_"), p)
	}
	return p
}

// ref queues the file behind a reference and returns the text to put in its
// place. References that are already correct in the copy are left unchanged.
func (m *mirrorer) ref(ctx context.Context, base *url.URL, raw string, asset bool) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return raw
	}
	r, err := url.Parse(trimmed)
	if err != nil {
		return raw
	}
	u := base.ResolveReference(r)
	if u.Scheme != "http" && u.Scheme != "https" {
		return raw
	}
	page := !asset && isPage(u)
	// Links to other sites stay as they are. Only their assets are copied.
	if !m.sameOrigin(u) && !asset {
		return raw
	}
	m.enqueue(ctx, job{u: u, page: page})

	absolute := r.IsAbs() || r.Host != ""
	if !absolute && u.RawQuery == "" && m.sameOrigin(base) {
		return raw
	}
	local := m.localPath(u, page)
	if page && u.RawQuery == "" {
		local = path.Clean("/" + u.Path)
	}
	out := (&url.URL{Path: local}).EscapedPath()
	if u.Fragment != "" {
		out += "#" + u.EscapedFragment()
	}
	return out
}

func (m *mirrorer) enqueue(ctx context.Context, j job) {
	k := key(j.u)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen[k] {
		return
	}
	if j.page {
		if m.pages >= m.opts.MaxPages {
			return
		}
		m.pages++
	} else {
		if m.files >= m.opts.MaxFiles {
			return
		}
		m.files++
	}
	m.seen[k] = true
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.sem <- struct{}{}
		defer func() { <-m.sem }()

		body, ctype, final, err := m.fetch(ctx, j.u)
		if err == nil {
			// Keep the requested path so references to it still resolve.
			base := j.u
			if j.page && m.sameOrigin(final) {
				base = final
				m.mu.Lock()
				m.seen[key(final)] = true
				m.mu.Unlock()
			}
			err = m.store(ctx, job{u: base, page: j.page, guess: j.guess}, body, ctype)
			if err == nil && base != j.u && key(base) != k {
				err = m.store(ctx, j, body, ctype)
			}
		}
		if err != nil && !j.guess {
			m.mu.Lock()
			m.res.Failures = append(m.res.Failures, fmt.Sprintf("%s: %v", j.u, err))
			m.mu.Unlock()
		}
	}()
}

func (m *mirrorer) fetch(ctx context.Context, u *url.URL) (body []byte, ctype string, final *url.URL, err error) {
	for attempt := 0; ; attempt++ {
		body, ctype, final, err = m.fetchOnce(ctx, u)
		if attempt == 2 || !errors.Is(err, errRetry) {
			return
		}
		select {
		case <-ctx.Done():
			return nil, "", nil, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * time.Second):
		}
	}
}

// errRetry marks responses that are worth requesting again.
var errRetry = errors.New("temporary server error")

func (m *mirrorer) fetchOnce(ctx context.Context, u *url.URL) ([]byte, string, *url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; clonx/0.2)")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, "", nil, fmt.Errorf("status %d: %w", resp.StatusCode, errRetry)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFileBytes+1))
	if err != nil {
		return nil, "", nil, err
	}
	if len(body) > maxFileBytes {
		return nil, "", nil, fmt.Errorf("larger than %d bytes", maxFileBytes)
	}
	ctype, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return body, ctype, resp.Request.URL, nil
}

// store rewrites references in a file and writes it to disk.
func (m *mirrorer) store(ctx context.Context, j job, body []byte, ctype string) error {
	page := ctype == "text/html"
	ext := strings.ToLower(path.Ext(j.u.Path))
	switch {
	case page:
		body = m.rewriteHTML(ctx, j.u, body)
	case ctype == "text/css" || ext == ".css":
		body = []byte(m.rewriteCSS(ctx, j.u, string(body)))
	case strings.Contains(ctype, "javascript") || ext == ".js" || ext == ".mjs":
		m.scanJS(ctx, j.u, string(body))
	}

	dest := filepath.Join(m.out, filepath.FromSlash(m.localPath(j.u, j.page)))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(dest, body, 0o644); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if page {
		m.res.Pages++
	} else {
		m.res.Assets++
	}
	return nil
}
