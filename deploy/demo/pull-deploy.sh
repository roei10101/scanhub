#!/usr/bin/env bash
# Pull-based deploy, run by scanhub-deploy.timer. The server fetches main
# and rebuilds the stack when main has moved, so no CI job needs a way
# into the server.
#
# Everything runs inside main() so bash has parsed the whole file before
# git reset can replace it.
set -euo pipefail

# On an IPv6-only host, image builds resolve names with a public resolver
# instead of the host's DNS64, so IPv4-only hosts such as github.com are
# unreachable from RUN steps. Pin them to the host's NAT64 addresses.
ipv6_build_hosts() {
	local host addr
	echo "services:"
	echo "  worker:"
	echo "    build:"
	echo "      extra_hosts:"
	for host in github.com codeload.github.com; do
		addr=$(getent ahostsv6 "$host" | awk 'NR == 1 {print $1}')
		if [[ -n $addr ]]; then echo "        - \"$host=$addr\""; fi
	done
}

main() {
	local src=${SCANHUB_SRC:-/opt/scanhub-src}
	local state_dir=/var/lib/scanhub-deploy
	mkdir -p "$state_dir"
	local compose=(docker compose -f "$src/deploy/demo/compose.yml")

	cd "$src"
	git fetch --quiet origin main
	local target deployed=""
	target=$(git rev-parse origin/main)
	[[ -f $state_dir/deployed ]] && deployed=$(<"$state_dir/deployed")

	if [[ $target != "$deployed" ]]; then
		echo "deploying ${target:0:12} (was ${deployed:0:12})"
		git reset --quiet --hard "$target"
		if [[ -z $(ip -4 route show default) ]]; then
			ipv6_build_hosts >"$state_dir/build-hosts.yml"
			compose+=(-f "$state_dir/build-hosts.yml")
		fi
		SCANHUB_VERSION=$(git describe --tags --always) "${compose[@]}" up -d --build --remove-orphans
		echo "$target" >"$state_dir/deployed"
		docker image prune -f --filter "until=72h" >/dev/null
	fi
}

main "$@"
