# clonx

Mirrors a website to a local folder and serves the copy.

```sh
go run ./cmd/clonx -serve 127.0.0.1:8080 https://example.com
```

The default engine suits static and server-rendered sites (Astro, Next.js
static export, plain HTML). It keeps the original URL paths, follows CSS
`url()` and `@import`, picks up file names referenced in JavaScript, and copies
CDN images and fonts into `_ext/`. Output goes to `<out>/<hostname>/`.

`-render` uses headless Chrome for client-rendered apps. Its output goes to
`<out>/<name>/mirror/`, copies same-domain assets only and skips files
referenced from inside CSS.

## Limits

- Anything that needs the original server (forms, APIs, logins) will not work.
- URLs that JavaScript builds at runtime are missed.
- `robots.txt` is not checked.

Only mirror sites you own or have permission to copy.
