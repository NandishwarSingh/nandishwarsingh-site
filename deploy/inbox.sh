#!/bin/sh
set -eu
ssh badal-core 'cat /var/lib/nandishwarsingh-contact/messages.jsonl 2>/dev/null' | python3 -m json.tool --json-lines
