#!/usr/bin/env bash
# Attach the host's cloudflared connector to the scanhub-edge network so
# it can reach the API as scanhub-api:8080. Safe to run repeatedly; it
# also repairs the link after cloudflared is recreated.
#
# Set SCANHUB_CLOUDFLARED to a container name to skip auto-detection.
set -euo pipefail

main() {
	local ids
	if [[ -n ${SCANHUB_CLOUDFLARED:-} ]]; then
		ids=$SCANHUB_CLOUDFLARED
	else
		ids=$(docker ps --format '{{.ID}} {{.Image}}' | awk '$2 ~ /cloudflared/ {print $1}')
	fi
	if [[ -z $ids ]]; then
		echo "connect-edge: no running cloudflared container found" >&2
		return 0
	fi

	local id mode
	for id in $ids; do
		mode=$(docker inspect -f '{{.HostConfig.NetworkMode}}' "$id")
		if [[ $mode == host ]]; then
			echo "connect-edge: $id uses host networking and cannot join scanhub-edge" >&2
			continue
		fi
		if ! docker inspect -f '{{json .NetworkSettings.Networks}}' "$id" | grep -q '"scanhub-edge"'; then
			docker network connect scanhub-edge "$id"
			echo "connect-edge: attached $id to scanhub-edge"
		fi
	done
}

main "$@"
