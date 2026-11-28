#!/bin/sh
set -eu

host=badal-core
web=/srv/nandishwarsingh-web
backups=/var/backups/nandishwarsingh
binary=/usr/local/bin/nandishwarsingh-contact

cd "$(dirname "$0")/.."

go test ./...
style_src=$(go run ./cmd/build | sed -n 's/^csp-style-src: //p')

live_csp=$(curl -fsSI https://nandishwarsingh.com/ | tr -d '\r' | grep -i '^content-security-policy:' || true)
for hash in $style_src; do
  case $live_csp in
    *"$hash"*) ;;
    *) echo "The live CSP does not allow $hash. Add it to style-src in the Caddy block first." >&2; exit 1 ;;
  esac
done

# The resume PDF is printed from the full resume the build writes to
# bin/resume.html (the home page is a shorter version of it).
chrome=${CHROME:-"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"}
"$chrome" --headless=new --disable-gpu --no-pdf-header-footer --print-to-pdf="$PWD/public/resume.pdf" "file://$PWD/bin/resume.html" 2>/dev/null
test -s public/resume.pdf || { echo "resume.pdf was not generated" >&2; exit 1; }
if command -v pdfinfo >/dev/null; then
  pages=$(pdfinfo public/resume.pdf | awk '/^Pages:/ {print $2}')
  test "$pages" -le 2 || { echo "resume.pdf is $pages pages, it should be at most 2" >&2; exit 1; }
fi

GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags=-s -o bin/nandishwarsingh-contact ./cmd/contact
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags=-s -o bin/nandishwarsingh-blog ./cmd/blog
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags=-s -o bin/nandishwarsingh-ask ./cmd/ask

ssh "$host" "mkdir -p $backups && cp -a $web $backups/\$(date +%Y%m%d%H%M%S) && ls -1dt $backups/* | tail -n +6 | xargs -r rm -rf"
rsync -rlt --delete public/ "$host:$web/"

if ! ssh "$host" "cmp -s $binary -" < bin/nandishwarsingh-contact; then
  scp -q bin/nandishwarsingh-contact "$host:$binary.new"
  ssh "$host" "chmod 755 $binary.new && mv $binary.new $binary && restorecon $binary && systemctl restart nandishwarsingh-contact"
fi

blog=/usr/local/bin/nandishwarsingh-blog
if ! ssh "$host" "cmp -s $blog -" < bin/nandishwarsingh-blog; then
  scp -q bin/nandishwarsingh-blog "$host:/tmp/nandishwarsingh-blog.new"
  ssh "$host" "sudo install -m 755 /tmp/nandishwarsingh-blog.new $blog && rm /tmp/nandishwarsingh-blog.new && sudo restorecon $blog && sudo systemctl restart nandishwarsingh-blog"
fi

ask=/usr/local/bin/nandishwarsingh-ask
if ! ssh "$host" "cmp -s $ask -" < bin/nandishwarsingh-ask; then
  scp -q bin/nandishwarsingh-ask "$host:$ask.new"
  ssh "$host" "chmod 755 $ask.new && mv $ask.new $ask && restorecon $ask && systemctl restart nandishwarsingh-ask"
fi

echo "Deployed https://nandishwarsingh.com"
