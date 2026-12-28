# nandishwarsingh.com

The code behind [nandishwarsingh.com](https://nandishwarsingh.com). Plain HTML pages generated from `content/`, with no external requests. A page gets 5,000 bytes, the home page 8,500, and a Linux lesson 40,000. Only the chat on `/ask/` runs JavaScript.

Three small Go servers sit behind it: `cmd/contact` stores messages from the contact form, `cmd/blog` is the private editor for the writing section, and `cmd/ask` answers the chat.

## Edit

- Text, projects, experience and posts: `content/site.json`
- Post bodies: `content/writing/<slug>.html`
- Linux lessons: `content/linux/<slug>.md`, listed in `content/linux.json`
- Layout and styles: `templates/`

## Build

Needs Go and the `brotli` CLI.

```sh
go run ./cmd/build
```

Writes the site to `public/` and fails if any page is over its size limit. For every page it also:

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

## License

The code is GPL-3.0. The writing, the Linux lessons, the resume and the images are mine and aren't covered by it. The MorphScreen files in `assets/ask` are Apache-2.0.
