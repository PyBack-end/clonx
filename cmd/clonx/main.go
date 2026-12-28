// Command clonx mirrors websites to a local directory.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Py-Back-end/clonx/browser"
	"github.com/Py-Back-end/clonx/cloner"
	"github.com/Py-Back-end/clonx/mirror"
)

var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "clonx:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 { usage(); return nil }
	if strings.HasPrefix(args[0], "-") { return legacy(args) }
	switch args[0] {
	case "help", "-h", "--help": usage(); return nil
	case "version", "--version", "-v": fmt.Println("clonx", version); return nil
	case "mirror": return mirrorCommand(args[1:])
	case "serve": return serveCommand(args[1:])
	case "inspect": return inspectCommand(args[1:])
	case "doctor": return doctorCommand()
	default: return fmt.Errorf("unknown command %q (run 'clonx --help')", args[0])
	}
}

func usage() {
	fmt.Print(`clonx - website mirroring CLI

Usage:
  clonx mirror [options] URL
  clonx serve [options] DIRECTORY
  clonx inspect DIRECTORY
  clonx doctor
  clonx version

Commands:
  mirror    Download a website into a local directory
  serve     Serve an existing local mirror over HTTP
  inspect   Summarize files in a mirror directory
  doctor    Check runtime dependencies
  version   Print the installed version

Mirror options:
  --out DIR       Output directory (default: clones)
  --name NAME     Output folder name (default: hostname)
  --pages N       Maximum pages (default: 200)
  --depth N       Maximum link depth for rendered mode (default: 3)
  --workers N     Concurrent asset downloads (default: 8)
  --timeout D     Overall timeout (default: 5m)
  --render        Render client-side JavaScript with headless Chrome
  --serve ADDR    Serve the completed static mirror afterwards

Examples:
  clonx mirror https://example.com
  clonx mirror https://example.com --render
  clonx mirror https://example.com --serve 127.0.0.1:8080
  clonx serve --addr 127.0.0.1:8080 clones/example.com
  clonx inspect clones/example.com

Only mirror websites you own or have permission to copy.
`)
}

func normalizeURL(raw string) (string, *url.URL, error) {
	if !strings.Contains(raw, "://") { raw = "https://" + raw }
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", nil, fmt.Errorf("invalid URL %q: use an http or https URL", raw)
	}
	return u.String(), u, nil
}

func mirrorCommand(args []string) error {
	fs := flag.NewFlagSet("mirror", flag.ContinueOnError)
	out := fs.String("out", "clones", "output directory")
	name := fs.String("name", "", "output folder name")
	pages := fs.Int("pages", 200, "maximum pages")
	depth := fs.Int("depth", 3, "maximum link depth")
	workers := fs.Int("workers", 8, "parallel downloads")
	timeout := fs.Duration("timeout", 5*time.Minute, "overall time limit")
	render := fs.Bool("render", false, "render client-side JavaScript with headless Chrome")
	serveAddr := fs.String("serve", "", "serve the mirror afterwards on this address")
	if err := fs.Parse(reorderFlags(args)); err != nil { return err }
	if fs.NArg() != 1 { return errors.New("usage: clonx mirror [options] URL") }
	target, u, err := normalizeURL(fs.Arg(0))
	if err != nil { return err }
	if *pages < 1 || *workers < 1 || *depth < 1 || *timeout <= 0 { return errors.New("pages, workers, depth and timeout must be positive") }
	folder := *name
	if folder == "" { folder = u.Hostname() }
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	var root string
	if *render {
		result, err := cloner.NewCloner(*out).MirrorSite(ctx, folder, target, cloner.MirrorOptions{MaxPages:*pages, MaxDepth:*depth, Workers:*workers})
		browser.Get().Close()
		if err != nil { return err }
		root = result.RootDir
		fmt.Printf("Saved %d pages and %d/%d assets to %s\n", result.PageCount, result.AssetsOK, result.AssetCount, root)
	} else {
		root = filepath.Join(*out, filepath.Base(folder))
		result, err := mirror.Mirror(ctx, target, root, mirror.Options{MaxPages:*pages, Workers:*workers})
		if err != nil { return err }
		fmt.Printf("Saved %d pages and %d assets to %s\n", result.Pages, result.Assets, root)
		for _, failure := range result.Failures { fmt.Println("  failed:", failure) }
	}
	if *serveAddr != "" { return serve(root, *serveAddr) }
	return nil
}

// reorderFlags accepts options both before and after the URL.
func reorderFlags(args []string) []string {
	boolFlags := map[string]bool{"--render": true}
	valueFlags := map[string]bool{"--out":true, "--name":true, "--pages":true, "--depth":true, "--workers":true, "--timeout":true, "--serve":true}
	var flags, positional []string
	for i:=0; i<len(args); i++ {
		a:=args[i]
		if boolFlags[a] || (strings.HasPrefix(a,"--render=")) { flags=append(flags,a); continue }
		if valueFlags[a] || hasValueFlag(a,valueFlags) {
			flags=append(flags,a)
			if !strings.Contains(a,"=") && i+1<len(args) { flags=append(flags,args[i+1]); i++ }
			continue
		}
		positional=append(positional,a)
	}
	return append(flags,positional...)
}

func hasValueFlag(arg string, flags map[string]bool) bool {
	if !strings.HasPrefix(arg,"--") { return false }
	name,_,_:=strings.Cut(arg,"=")
	return flags[name]
}

func serveCommand(args []string) error {
	fs:=flag.NewFlagSet("serve",flag.ContinueOnError)
	addr:=fs.String("addr","127.0.0.1:8080","listen address")
	if err:=fs.Parse(args); err!=nil{return err}
	if fs.NArg()!=1{return errors.New("usage: clonx serve [--addr HOST:PORT] DIRECTORY")}
	return serve(fs.Arg(0),*addr)
}

func serve(dir,addr string) error {
	info,err:=os.Stat(dir); if err!=nil{return fmt.Errorf("cannot access mirror directory: %w",err)}
	if !info.IsDir(){return fmt.Errorf("%s is not a directory",dir)}
	listener,err:=net.Listen("tcp",addr); if err!=nil{return fmt.Errorf("listen on %s: %w",addr,err)}
	fmt.Printf("Serving %s at http://%s (Ctrl+C to stop)\n",dir,listener.Addr())
	return http.Serve(listener,mirror.Handler(dir))
}

func inspectCommand(args []string) error {
	if len(args)!=1{return errors.New("usage: clonx inspect DIRECTORY")}
	var pages,files int; var size int64
	err:=filepath.WalkDir(args[0],func(path string,e os.DirEntry,err error)error{
		if err!=nil{return err}; if e.IsDir(){return nil}
		info,err:=e.Info();if err!=nil{return err};files++;size+=info.Size()
		ext:=strings.ToLower(filepath.Ext(path));if ext==".html"||ext==".htm"{pages++};return nil
	})
	if err!=nil{return err}
	fmt.Printf("Mirror: %s\nPages: %d\nFiles: %d\nSize: %s\n",args[0],pages,files,humanBytes(size))
	return nil
}

func humanBytes(n int64) string {
	const unit=1024
	if n<unit{return fmt.Sprintf("%d B",n)}
	div,exp:=int64(unit),0
	for v:=n/unit;v>=unit;v/=unit{div*=unit;exp++}
	return fmt.Sprintf("%.1f %ciB",float64(n)/float64(div),"KMGTPE"[exp])
}

func doctorCommand() error {
	fmt.Println("ClonX",version)
	for _,name:=range []string{"google-chrome","google-chrome-stable","chromium","chromium-browser","chrome"}{
		if p,err:=exec.LookPath(name);err==nil{fmt.Println("Headless browser:",p);return nil}
	}
	fmt.Println("Headless browser: not found (needed only for --render)")
	fmt.Println("Static mirroring: ready")
	return nil
}

// legacy preserves the original clonx -flags URL interface.
func legacy(args []string) error {
	fs:=flag.NewFlagSet("clonx",flag.ContinueOnError)
	out:=fs.String("out","clones","output directory");name:=fs.String("name","","folder name")
	pages:=fs.Int("pages",200,"maximum pages");depth:=fs.Int("depth",3,"maximum link depth")
	workers:=fs.Int("workers",8,"parallel downloads");timeout:=fs.Duration("timeout",5*time.Minute,"overall time limit")
	render:=fs.Bool("render",false,"render pages in headless Chrome");serveAddr:=fs.String("serve","","serve the copy on this address")
	if err:=fs.Parse(args);err!=nil{return err};if fs.NArg()!=1{return errors.New("expected one URL")}
	converted:=[]string{"--out",*out,"--pages",fmt.Sprint(*pages),"--depth",fmt.Sprint(*depth),"--workers",fmt.Sprint(*workers),"--timeout",timeout.String()}
	if *name!=""{converted=append(converted,"--name",*name)};if *render{converted=append(converted,"--render")}
	if *serveAddr!=""{converted=append(converted,"--serve",*serveAddr)};converted=append(converted,fs.Arg(0))
	return mirrorCommand(converted)
}
