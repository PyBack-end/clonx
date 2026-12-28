# clonx

Mirrors a website to a local folder. Extracted from the VOID cloner.

```sh
go run ./cmd/clonx [flags] <url>
go run ./cmd/clonx -pages 10 -out clones example.com
```

Output goes to `<out>/<name>/mirror/`, with `meta.json` and `design-system.json`.
Chrome is used for JavaScript-heavy sites and design extraction; it is
downloaded on first use if not installed.

## Limits

- Only assets on the same domain are copied.
- Files referenced from inside CSS are not downloaded.
- `robots.txt` is not checked.

Only mirror sites you own or have permission to copy.
