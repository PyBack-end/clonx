package mirror

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMirrorAndServe(t *testing.T) {
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("font"))
	}))
	defer cdn.Close()

	files := map[string][2]string{
		"/": {"text/html", `<link rel="stylesheet" href="/_astro/a.css" integrity="x">` +
			`<a href="/mission#top">m</a><a href="https://elsewhere.invalid/">out</a>` +
			`<img src="/img?w=1" srcset="/s.png 1x, /l.png 2x">` +
			`<astro-island component-url="/_astro/island.js"></astro-island>`},
		"/mission":          {"text/html", `<p>mission</p>`},
		"/_astro/a.css":     {"text/css", `@font-face{src:url(` + cdn.URL + `/f.woff2)} b{background:url("../bg.png")}`},
		"/_astro/island.js": {"text/javascript", `import("./chunk.js");const d=["_astro/dep.js"]`},
		"/_astro/chunk.js":  {"text/javascript", `1`},
		"/_astro/dep.js":    {"text/javascript", `1`},
		"/bg.png":           {"image/png", "bg"},
		"/img":              {"image/png", "img"},
		"/s.png":            {"image/png", "s"},
		"/l.png":            {"image/png", "l"},
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", f[0])
		w.Write([]byte(f[1]))
	}))
	defer site.Close()

	dir := t.TempDir()
	res, err := Mirror(context.Background(), site.URL, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Pages != 2 || len(res.Failures) != 0 {
		t.Fatalf("pages=%d failures=%v", res.Pages, res.Failures)
	}

	copied := httptest.NewServer(Handler(dir))
	defer copied.Close()
	get := func(p string) string {
		r, err := http.Get(copied.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		if r.StatusCode != 200 {
			t.Errorf("GET %s: %d", p, r.StatusCode)
		}
		b, _ := io.ReadAll(r.Body)
		return string(b)
	}
	for _, p := range []string{"/mission", "/_astro/chunk.js", "/_astro/dep.js", "/bg.png", "/s.png", "/l.png"} {
		get(p)
	}
	index, css := get("/"), get("/_astro/a.css")
	if strings.Contains(index, "integrity") || !strings.Contains(index, "elsewhere.invalid") {
		t.Errorf("index: %s", index)
	}
	if strings.Contains(css, cdn.URL) {
		t.Errorf("css still points at the CDN: %s", css)
	}
	start := strings.Index(css, "/_ext/")
	get(css[start : start+strings.Index(css[start:], ")")])
	img := index[strings.Index(index, `src="/img`)+5:]
	if got := get(img[:strings.Index(img, `"`)]); got != "img" {
		t.Errorf("query asset: %q", got)
	}
}
