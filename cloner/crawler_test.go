package cloner

import (
	"net/url"
	"testing"
)

func TestURLToLocalPath(t *testing.T) {
	base, _ := url.Parse("https://example.com/")
	for in, want := range map[string]string{
		"https://example.com/":                        "index.html",
		"https://example.com/about/":                  "about/index.html",
		"https://example.com/a/page.html":             "a/page.html",
		"https://example.com/%2e%2e/%2e%2e/evil.html": "evil.html",
	} {
		if got := urlToLocalPath(in, base); got != want {
			t.Errorf("urlToLocalPath(%q) = %q, want %q", in, got, want)
		}
	}
}
