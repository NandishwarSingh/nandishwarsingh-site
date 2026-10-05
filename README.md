# nandishwarsingh.com

Personal site. Plain HTML pages generated from `content/`, each one under 5,000 bytes with no external requests and no JavaScript. A small Go server stores messages from the contact form.

## Edit

- Text, projects, experience and posts: `content/site.json`
- Post bodies: `content/writing/<slug>.html`
- Layout and styles: `templates/`

## Build

Needs Go and the `brotli` CLI.

```sh
go run ./cmd/build
```

Writes the site to `public/` and fails if any page is over 5,000 bytes. For every page it also:

- mines a nonce so the page's SHA-256 starts with seven zeros (nonces are cached in `proofs.json`, so only changed pages are mined again)
- writes Brotli and gzip copies, plus a diff against the shared `dictionary` for browsers that support compression dictionaries
- decompresses every copy and fails if it doesn't match the page byte for byte

Preview with `python3 -m http.server -d public`.

## Test

```sh
go test ./...
```

## Deploy

```sh
deploy/deploy.sh
```

If any `templates/style*.css` changed, put the `csp-style-src` line from the build into `style-src` in the server's Caddy block first. The script stops until they match.

## Messages

```sh
deploy/inbox.sh
```
