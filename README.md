# nandishwarsingh.com

Personal site. Plain HTML pages generated from `content/`, each one under 5,000 bytes with no external requests and no JavaScript. A small Go server stores messages from the contact form.

## Edit

- Text, projects, experience and posts: `content/site.json`
- Post bodies: `content/writing/<slug>.html`
- Layout and styles: `templates/`

## Build

```sh
go run ./cmd/build
```

Writes the site to `public/`, prints each page's size and fails if any page is over 5,000 bytes. Preview with `python3 -m http.server -d public`.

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
