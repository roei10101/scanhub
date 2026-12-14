#!/usr/bin/env bash
# One-time setup of the scanhub demo on a Docker host. Run as root:
#
#   curl -fsSL https://raw.githubusercontent.com/roei10101/scanhub/main/deploy/demo/install.sh -o install.sh
#   bash install.sh
#
# It clones the repository, writes random secrets, creates the Cloudflare
# Tunnel (this step prints a sign-in link to open in a browser), installs
# the deploy timer and runs the first deploy. Running it again is safe: existing
# secrets and the checkout are kept.
set -euo pipefail

main() {
	local src=/opt/scanhub-src
	local repo=https://github.com/roei10101/scanhub.git

	[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
	command -v docker >/dev/null || { echo "docker is required" >&2; exit 1; }
	docker compose version >/dev/null || { echo "docker compose v2 is required" >&2; exit 1; }

	if [[ ! -d $src/.git ]]; then
		git clone --quiet "$repo" "$src"
	fi

	local env_file=$src/deploy/demo/.env
	if [[ ! -f $env_file ]]; then
		(
			umask 077
			printf 'POSTGRES_PASSWORD=%s\nSCANHUB_JWT_SECRET=%s\n' \
				"$(openssl rand -hex 24)" "$(openssl rand -hex 32)" >"$env_file"
		)
		echo "wrote secrets to $env_file"
	fi

	"$src/deploy/demo/tunnel-setup.sh"

	install -m 0644 "$src"/deploy/demo/systemd/scanhub-deploy.{service,timer} /etc/systemd/system/
	systemctl daemon-reload
	systemctl enable --quiet --now scanhub-deploy.timer

	echo "first deploy, building images..."
	systemctl start scanhub-deploy.service
	docker compose -f "$src/deploy/demo/compose.yml" ps --format '{{.Service}}: {{.Status}}'
	echo
	echo "done. In Cloudflare, point the VPC service at 127.0.0.1, HTTP port 18080, on the tunnel above."
}

main "$@"
