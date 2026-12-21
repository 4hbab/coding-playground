#!/usr/bin/env bash
# One-time setup of a fresh Debian VM on Google Compute Engine for PyPlayground.
#
#   sudo bash setup-vm.sh
#
# Installs Docker Engine + the compose plugin and cloudflared, adds swap (an e2-micro has
# 1 GB of RAM), caps Docker's log size, and clones the app into /opt/pyplayground.
# Safe to run again. It does not start the app or the tunnel: see docs/DEPLOY.md.
set -euo pipefail

if [[ $EUID -ne 0 ]]; then
  echo "Run with sudo." >&2
  exit 1
fi

APP_DIR=/opt/pyplayground
REPO_URL=https://github.com/4hbab/coding-playground.git
APP_USER=${SUDO_USER:-root}

# --- Swap: the Go build and the sandbox pool don't fit in 1 GB of RAM on their own ---
# The sandbox containers can't use it (their MemorySwap equals their memory limit).
if ! swapon --show=NAME --noheadings | grep -qx /swapfile; then
  fallocate -l 2G /swapfile
  chmod 600 /swapfile
  mkswap /swapfile
  swapon /swapfile
  grep -q '^/swapfile ' /etc/fstab || echo '/swapfile none swap sw 0 0' >> /etc/fstab
fi

# --- Package repositories: Docker and Cloudflare ---
apt-get update
apt-get install -y ca-certificates curl git
install -m 0755 -d /etc/apt/keyrings

. /etc/os-release
curl -fsSL "https://download.docker.com/linux/${ID}/gpg" -o /etc/apt/keyrings/docker.asc
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/${ID} ${VERSION_CODENAME} stable" \
  > /etc/apt/sources.list.d/docker.list

curl -fsSL https://pkg.cloudflare.com/cloudflare-public-v2.gpg -o /etc/apt/keyrings/cloudflare-public-v2.gpg
echo "deb [signed-by=/etc/apt/keyrings/cloudflare-public-v2.gpg] https://pkg.cloudflare.com/cloudflared any main" \
  > /etc/apt/sources.list.d/cloudflared.list

apt-get update
apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin cloudflared

# --- Docker: keep container logs from filling the 30 GB disk ---
if [[ ! -f /etc/docker/daemon.json ]]; then
  cat > /etc/docker/daemon.json <<'JSON'
{
  "log-driver": "json-file",
  "log-opts": { "max-size": "10m", "max-file": "3" }
}
JSON
  systemctl restart docker
fi
systemctl enable --now docker
[[ $APP_USER != root ]] && usermod -aG docker "$APP_USER"

# --- The app ---
if [[ ! -d $APP_DIR/.git ]]; then
  git clone "$REPO_URL" "$APP_DIR"
fi
# docker-compose.yml adds the app to the socket's group; on Linux that's the docker group.
echo "DOCKER_GID=$(stat -c %g /var/run/docker.sock)" > "$APP_DIR/.env"
chown -R "$APP_USER:$APP_USER" "$APP_DIR"

echo
echo "Done. Next: copy .env.production to $APP_DIR, then 'docker compose up -d --build' there."
echo "Log out and back in once so '$APP_USER' can use docker without sudo."
