package mirror

import (
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Handler serves a mirrored site. Paths such as /about are answered with
// about/index.html without a redirect, so relative references behave as they
// did on the original site.
func Handler(dir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := path.Clean("/" + r.URL.Path)
		candidates := []string{p, path.Join(p, "index.html")}
		if q := r.URL.RawQuery; q != "" {
			sum := sha1.Sum([]byte(q))
			tag := "." + hex.EncodeToString(sum[:4])
			e := path.Ext(p)
			candidates = append([]string{
				strings.TrimSuffix(p, e) + tag + e,
				path.Join(p, "index"+tag+".html"),
			}, candidates...)
		}
		for _, c := range candidates {
			file := filepath.Join(dir, filepath.FromSlash(c))
			f, err := os.Open(file)
			if err != nil {
				continue
			}
			info, err := f.Stat()
			if err != nil || info.IsDir() {
				f.Close()
				continue
			}
			defer f.Close()
			http.ServeContent(w, r, info.Name(), info.ModTime(), f)
			return
		}
		http.NotFound(w, r)
	})
}
