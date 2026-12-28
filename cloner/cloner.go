package cloner

import (
	"context"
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
	"time"

	"golang.org/x/net/html"
)

// Clone — A complete clone of a website
type Clone struct {
	URL          string            `json:"url"`
	HTML         string            `json:"html"`
	CSSFiles     map[string]string `json:"css_files"`
	JSFiles      map[string]string `json:"js_files"`
	Images       []ImageAsset      `json:"images"`
	Fonts        []string          `json:"fonts"`
	DesignSystem DesignSystem      `json:"design_system"`
	Structure    []Section         `json:"structure"`
	Meta         CloneMeta         `json:"meta"`
	LocalPath    string            `json:"local_path"`
	Rendered     bool              `json:"rendered_with_chrome"`
}

// ImageAsset — Downloaded image
type ImageAsset struct {
	OriginalURL string `json:"original_url"`
	LocalPath   string `json:"local_path"`
	Alt         string `json:"alt"`
}

// DesignSystem — Extracted design tokens
type DesignSystem struct {
	Colors struct {
		Primary   string   `json:"primary"`
		Secondary string   `json:"secondary"`
		Accent    string   `json:"accent"`
		AllColors []string `json:"all_colors"`
	} `json:"colors"`
	Fonts struct {
		Headings    string   `json:"headings"`
		Body        string   `json:"body"`
		GoogleFonts []string `json:"google_fonts"`
	} `json:"fonts"`
}

// Section — Identified page section
type Section struct {
	Type    string `json:"type"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

// CloneMeta — Metadata about the clone
type CloneMeta struct {
	BusinessName string    `json:"business_name"`
	ClonedAt     time.Time `json:"cloned_at"`
	StatusCode   int       `json:"status_code"`
	ContentType  string    `json:"content_type"`
	Size         int       `json:"size_bytes"`
	Rendered     bool      `json:"rendered_with_chrome"`
}

// Cloner — Website cloner
type Cloner struct {
	client  *http.Client
	baseDir string
}

func NewCloner(baseDir string) *Cloner {
	return &Cloner{
		client: &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return nil
			},
		},
		baseDir: baseDir,
	}
}

// Clone — Clone a full website (static fast-path, headless fallback for SPAs)
func (c *Cloner) Clone(ctx context.Context, businessName, websiteURL string) (*Clone, error) {
	if websiteURL == "" {
		return nil, fmt.Errorf("no URL provided")
	}
	if !strings.HasPrefix(websiteURL, "http") {
		websiteURL = "https://" + websiteURL
	}

	log.Printf("🔄 Cloning website: %s", websiteURL)

	rawHTML, statusCode, contentType, err := c.fetchRaw(ctx, websiteURL)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch %s: %w", websiteURL, err)
	}

	var (
		htmlToParse string
		renderer    *RenderedPage
		rendered    bool
	)
	if LooksLikeSPA(rawHTML) {
		log.Printf("[Cloner] SPA detected — rendering with headless Chrome")
		rp, err := RenderWithChrome(ctx, websiteURL)
		if err != nil {
			log.Printf("[Cloner] Headless render failed, falling back to raw HTML: %v", err)
			htmlToParse = rawHTML
		} else {
			renderer = rp
			htmlToParse = rp.HTML
			rendered = true
			if rp.FinalURL != "" {
				websiteURL = rp.FinalURL
			}
		}
	} else {
		htmlToParse = rawHTML
	}
	if renderer != nil {
		defer renderer.Page.Close()
	}

	clone := &Clone{
		URL:      websiteURL,
		HTML:     htmlToParse,
		CSSFiles: make(map[string]string),
		JSFiles:  make(map[string]string),
		Images:   []ImageAsset{},
		Rendered: rendered,
		Meta: CloneMeta{
			BusinessName: businessName,
			ClonedAt:     time.Now(),
			StatusCode:   statusCode,
			ContentType:  contentType,
			Size:         len(htmlToParse),
			Rendered:     rendered,
		},
	}

	doc, err := html.Parse(strings.NewReader(htmlToParse))
	if err != nil {
		return nil, fmt.Errorf("failed to parse HTML: %w", err)
	}

	slug := slugify(businessName)
	localPath := filepath.Join(c.baseDir, slug, "original")
	if err := os.MkdirAll(localPath, 0755); err != nil {
		return nil, fmt.Errorf("failed to create clone dir: %w", err)
	}
	clone.LocalPath = localPath

	getBytes := func(u string) ([]byte, error) {
		if renderer != nil {
			return renderer.FetchAsset(ctx, u)
		}
		return c.fetchBytesOnly(ctx, u)
	}

	c.downloadCSS(ctx, doc, websiteURL, clone, localPath, getBytes)
	c.downloadJS(ctx, doc, websiteURL, clone, localPath, getBytes)
	c.downloadImages(ctx, doc, websiteURL, clone, localPath, getBytes)

	if renderer != nil {
		clone.DesignSystem = extractComputedDesign(renderer.Page, clone)
	}
	if clone.DesignSystem.Colors.Primary == "" {
		clone.DesignSystem = extractDesignSystem(clone)
	}

	clone.Structure = identifyStructure(doc)

	if err := RewriteClone(clone); err != nil {
		log.Printf("[Cloner] Warning: path rewriting failed: %v", err)
	}

	if err := c.saveClone(clone); err != nil {
		return nil, fmt.Errorf("failed to save clone: %w", err)
	}

	log.Printf("✅ Cloned %s → %s (%d CSS, %d JS, %d images, rendered=%v)",
		websiteURL, localPath, len(clone.CSSFiles), len(clone.JSFiles), len(clone.Images), rendered)

	return clone, nil
}

// ─── HTTP ──────────────────────────────────────────────────────────────

func (c *Cloner) fetchRaw(ctx context.Context, url string) (string, int, string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", 0, "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; clonx/0.1)")
	resp, err := c.client.Do(req)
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

func (c *Cloner) fetchBytesOnly(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; clonx/0.1)")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

// ─── Asset downloaders ─────────────────────────────────────────────────

func (c *Cloner) downloadCSS(ctx context.Context, doc *html.Node, baseURL string, clone *Clone, localPath string, get func(string) ([]byte, error)) {
	cssDir := filepath.Join(localPath, "css")
	os.MkdirAll(cssDir, 0755)
	for _, link := range findAllNodes(doc, "link") {
		rel := strings.ToLower(getAttr(link, "rel"))
		href := getAttr(link, "href")
		if rel != "stylesheet" || href == "" {
			continue
		}
		cssURL := resolveURL(baseURL, href)
		body, err := get(cssURL)
		if err != nil {
			continue
		}
		clone.CSSFiles[href] = string(body)
		filename := localFilename(href, ".css")
		os.WriteFile(filepath.Join(cssDir, filename), body, 0644)

		if strings.Contains(href, "fonts.googleapis.com") {
			fontFamilyRe := regexp.MustCompile(`family=([^&:]+)`)
			for _, m := range fontFamilyRe.FindAllStringSubmatch(href, -1) {
				if len(m) > 1 {
					clone.Fonts = append(clone.Fonts, strings.Split(m[1], "|")...)
				}
			}
		}
	}
}

func (c *Cloner) downloadJS(ctx context.Context, doc *html.Node, baseURL string, clone *Clone, localPath string, get func(string) ([]byte, error)) {
	jsDir := filepath.Join(localPath, "js")
	os.MkdirAll(jsDir, 0755)
	for _, script := range findAllNodes(doc, "script") {
		src := getAttr(script, "src")
		if src == "" {
			continue
		}
		jsURL := resolveURL(baseURL, src)
		body, err := get(jsURL)
		if err != nil {
			continue
		}
		clone.JSFiles[src] = string(body)
		filename := localFilename(src, ".js")
		os.WriteFile(filepath.Join(jsDir, filename), body, 0644)
	}
}

func (c *Cloner) downloadImages(ctx context.Context, doc *html.Node, baseURL string, clone *Clone, localPath string, get func(string) ([]byte, error)) {
	imgDir := filepath.Join(localPath, "images")
	os.MkdirAll(imgDir, 0755)
	seen := make(map[string]bool)
	for _, img := range findAllNodes(doc, "img") {
		src := getAttr(img, "src")
		alt := getAttr(img, "alt")
		if src == "" || strings.HasPrefix(src, "data:") || seen[src] {
			continue
		}
		seen[src] = true
		imgURL := resolveURL(baseURL, src)
		body, err := get(imgURL)
		if err != nil {
			continue
		}
		filename := sanitizeFilename(filepath.Base(src))
		if filename == "" || filename == "." {
			filename = fmt.Sprintf("image-%d.jpg", len(clone.Images))
		}
		localImgPath := filepath.Join("images", filename)
		os.WriteFile(filepath.Join(localPath, localImgPath), body, 0644)
		clone.Images = append(clone.Images, ImageAsset{
			OriginalURL: src,
			LocalPath:   localImgPath,
			Alt:         alt,
		})
		if len(clone.Images) >= 50 {
			break
		}
	}
}

// ─── Save ──────────────────────────────────────────────────────────────

func (c *Cloner) saveClone(clone *Clone) error {
	htmlPath := filepath.Join(clone.LocalPath, "index.html")
	if err := os.WriteFile(htmlPath, []byte(clone.HTML), 0644); err != nil {
		return err
	}

	designPath := filepath.Join(clone.LocalPath, "design-system.json")
	designData, _ := json.MarshalIndent(clone.DesignSystem, "", "  ")
	if err := os.WriteFile(designPath, designData, 0644); err != nil {
		return err
	}

	structPath := filepath.Join(clone.LocalPath, "structure.json")
	structData, _ := json.MarshalIndent(clone.Structure, "", "  ")
	if err := os.WriteFile(structPath, structData, 0644); err != nil {
		return err
	}

	metaPath := filepath.Join(clone.LocalPath, "meta.json")
	metaData, _ := json.MarshalIndent(clone.Meta, "", "  ")
	if err := os.WriteFile(metaPath, metaData, 0644); err != nil {
		return err
	}

	cssDir := filepath.Join(clone.LocalPath, "css")
	os.MkdirAll(cssDir, 0755)
	for originalPath, content := range clone.CSSFiles {
		filename := localFilename(originalPath, ".css")
		os.WriteFile(filepath.Join(cssDir, filename), []byte(content), 0644)
	}

	jsDir := filepath.Join(clone.LocalPath, "js")
	os.MkdirAll(jsDir, 0755)
	for originalPath, content := range clone.JSFiles {
		filename := localFilename(originalPath, ".js")
		os.WriteFile(filepath.Join(jsDir, filename), []byte(content), 0644)
	}
	return nil
}

// ─── HTML helpers ──────────────────────────────────────────────────────

func findAllNodes(n *html.Node, tag string) []*html.Node {
	var nodes []*html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == tag {
			nodes = append(nodes, node)
		}
		for ch := node.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return nodes
}

func resolveURL(base, ref string) string {
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		return ref
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return ref
	}
	refURL, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return baseURL.ResolveReference(refURL).String()
}

func slugify(name string) string {
	slug := strings.ToLower(name)
	slug = regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(slug, "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		slug = "website"
	}
	return slug
}
