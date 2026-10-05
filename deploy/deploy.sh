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

GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags=-s -o bin/nandishwarsingh-contact ./cmd/contact

ssh "$host" "mkdir -p $backups && cp -a $web $backups/\$(date +%Y%m%d%H%M%S) && ls -1dt $backups/* | tail -n +6 | xargs -r rm -rf"
rsync -rlt --delete public/ "$host:$web/"

if ! ssh "$host" "cmp -s $binary -" < bin/nandishwarsingh-contact; then
  scp -q bin/nandishwarsingh-contact "$host:$binary.new"
  ssh "$host" "chmod 755 $binary.new && mv $binary.new $binary && restorecon $binary && systemctl restart nandishwarsingh-contact"
fi

echo "Deployed https://nandishwarsingh.com"
