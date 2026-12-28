// Command clonx mirrors a website to a local folder and serves the copy.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PyBack-end/clonx/browser"
	"github.com/PyBack-end/clonx/cloner"
	"github.com/PyBack-end/clonx/mirror"
)

func main() {
	out := flag.String("out", "clones", "output directory")
	name := flag.String("name", "", "folder name (default: the site's hostname)")
	pages := flag.Int("pages", 200, "maximum pages")
	depth := flag.Int("depth", 3, "maximum link depth (with -render)")
	workers := flag.Int("workers", 8, "parallel asset downloads")
	timeout := flag.Duration("timeout", 5*time.Minute, "overall time limit")
	render := flag.Bool("render", false, "render pages in headless Chrome (for client-rendered apps)")
	serve := flag.String("serve", "", "serve the copy on this address afterwards, e.g. 127.0.0.1:8080")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: clonx [flags] <url>")
		flag.PrintDefaults()
	}
	flag.Parse()

	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	target := flag.Arg(0)
	if !strings.Contains(target, "://") {
		target = "https://" + target
	}
	u, err := url.Parse(target)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		fmt.Fprintln(os.Stderr, "clonx: invalid URL:", flag.Arg(0))
		os.Exit(2)
	}
	if *name == "" {
		*name = u.Hostname()
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	if !*render {
		// The hostname or -name is used as a single folder under -out.
		dir := filepath.Join(*out, filepath.Base(strings.ReplaceAll(*name, ":", "_")))
		res, err := mirror.Mirror(ctx, target, dir, mirror.Options{MaxPages: *pages, Workers: *workers})
		if err != nil {
			fmt.Fprintln(os.Stderr, "clonx:", err)
			os.Exit(1)
		}
		fmt.Printf("Saved %d pages and %d assets to %s\n", res.Pages, res.Assets, dir)
		for _, f := range res.Failures {
			fmt.Println("  failed:", f)
		}
		if *serve != "" {
			fmt.Printf("Serving on http://%s (Ctrl+C to stop)\n", *serve)
			if err := http.ListenAndServe(*serve, mirror.Handler(dir)); err != nil {
				fmt.Fprintln(os.Stderr, "clonx:", err)
				os.Exit(1)
			}
		}
		return
	}

	res, err := cloner.NewCloner(*out).MirrorSite(ctx, *name, target, cloner.MirrorOptions{
		MaxPages: *pages,
		MaxDepth: *depth,
		Workers:  *workers,
	})
	browser.Get().Close()
	if err != nil {
		fmt.Fprintln(os.Stderr, "clonx:", err)
		os.Exit(1)
	}

	fmt.Printf("Saved %d pages and %d/%d assets to %s\n", res.PageCount, res.AssetsOK, res.AssetCount, res.RootDir)
	for _, f := range res.Failures {
		fmt.Println("  failed:", f)
	}
}
