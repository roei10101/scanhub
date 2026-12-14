#!/usr/bin/env bash
# Pull-based deploy, run by scanhub-deploy.timer. The server fetches main
# and rebuilds the stack when main has moved, so no CI job needs a way
# into the server.
#
# Everything runs inside main() so bash has parsed the whole file before
# git reset can replace it.
set -euo pipefail

main() {
	local src=${SCANHUB_SRC:-/opt/scanhub-src}
	local state_dir=/var/lib/scanhub-deploy
	local compose=(docker compose -f "$src/deploy/demo/compose.yml")

	cd "$src"
	git fetch --quiet origin main
	local target deployed=""
	target=$(git rev-parse origin/main)
	[[ -f $state_dir/deployed ]] && deployed=$(<"$state_dir/deployed")

	if [[ $target != "$deployed" ]]; then
		echo "deploying ${target:0:12} (was ${deployed:0:12})"
		git reset --quiet --hard "$target"
		SCANHUB_VERSION=$(git describe --tags --always) "${compose[@]}" up -d --build --remove-orphans
		mkdir -p "$state_dir"
		echo "$target" >"$state_dir/deployed"
		docker image prune -f --filter "until=72h" >/dev/null
	fi

	"$src/deploy/demo/connect-edge.sh"
}

main "$@"
