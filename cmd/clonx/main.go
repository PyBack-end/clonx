// Command clonx mirrors a website to a local folder.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/PyBack-end/clonx/browser"
	"github.com/PyBack-end/clonx/cloner"
)

func main() {
	out := flag.String("out", "clones", "output directory")
	name := flag.String("name", "", "folder name (default: the site's hostname)")
	pages := flag.Int("pages", 30, "maximum pages")
	depth := flag.Int("depth", 3, "maximum link depth")
	workers := flag.Int("workers", 5, "parallel asset downloads")
	timeout := flag.Duration("timeout", 5*time.Minute, "overall time limit")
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
	res, err := cloner.NewCloner(*out).MirrorSite(ctx, *name, target, cloner.MirrorOptions{
		MaxPages: *pages,
		MaxDepth: *depth,
		Workers:  *workers,
	})
	cancel()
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
