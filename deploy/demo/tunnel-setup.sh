#!/usr/bin/env bash
# Creates the Cloudflare Tunnel that the demo's cloudflared service runs.
# Needs a person once: it prints a Cloudflare sign-in link, and continues
# after the link is opened and a zone is authorized in the browser.
#
# The tunnel credentials end up in the scanhub-cloudflared volume. The
# account certificate that login downloads can manage DNS for the whole
# zone, so it is deleted as soon as the tunnel exists.
set -euo pipefail

main() {
	local name=${1:-scanhub-demo}
	local vol=scanhub-cloudflared
	local image=cloudflare/cloudflared:2026.12.0

	docker volume create "$vol" >/dev/null
	if docker run --rm -v "$vol:/c" alpine:3 test -f /c/config.yml; then
		echo "tunnel already configured"
		return 0
	fi

	cf() {
		docker run --rm --network host --user 0 -e HOME=/root \
			-v "$vol:/root/.cloudflared" "$image" "$@"
	}

	echo "Open the link below in a browser signed in to Cloudflare and authorize a zone."
	cf tunnel login
	cf tunnel create "$name"

	# Write the config, drop the account certificate and hand the
	# credentials to the non-root user the cloudflared image runs as.
	docker run --rm -v "$vol:/c" alpine:3 sh -euc '
		creds=$(ls /c/*.json)
		id=$(basename "$creds" .json)
		printf "tunnel: %s\ncredentials-file: /etc/cloudflared/%s.json\nprotocol: quic\n" "$id" "$id" >/c/config.yml
		rm -f /c/cert.pem
		chown -R 65532:65532 /c
		chmod 600 "$creds"
		echo "tunnel id: $id"
	'
}

main "$@"
