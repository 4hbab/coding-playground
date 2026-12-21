# Deploying PyPlayground

How the public site runs, how to set it up from scratch, and how to operate it.
Everything here is free: a Google Cloud free-tier VM, and a Cloudflare account on the Workers
free plan.

```
Visitor ──HTTPS──▶ Worker (pyplayground.<subdomain>.workers.dev)
                     │  Workers VPC service "pyplayground-app" → 127.0.0.1:8080
                     ▼
                   Cloudflare Tunnel "pyplayground"
                     │  outbound connection from the VM; no open ports for the app
                     ▼
GCE VM ─ cloudflared (systemd) ──▶ 127.0.0.1:8080 ─ Docker: Go server ──▶ sandbox containers
                                                         └─ SQLite in the app-data volume
```

- **Worker** ([`worker/`](../worker)): the public address. It overwrites `X-Client-IP` with the
  visitor's real IP (the app uses it for rate limits) and forwards the request through a
  [Workers VPC](https://developers.cloudflare.com/workers-vpc/) service binding.
- **Tunnel + cloudflared**: `cloudflared` runs on the VM as a systemd service and keeps an
  outbound connection to Cloudflare. The VPC service sends requests down it to `127.0.0.1:8080`.
- **App**: the Go server, started by [`docker-compose.yml`](../docker-compose.yml) and bound to
  `127.0.0.1:8080` only. It starts the sandbox containers through the VM's Docker socket.
- **VM**: a Google Compute Engine `e2-micro` (free tier) running Debian 13. Server mode needs a
  Docker daemon, so serverless options such as Cloud Run can't host it.

The live site: <https://pyplayground.crowdpulse-labs.workers.dev>

Any Linux machine with Docker works the same way (the site used to run on a Mac with Docker
Desktop); only step 3 is specific to Google Cloud.

## One-time setup

You need a Cloudflare account, a Google Cloud account with a billing account (required even
for the free tier), and on your computer: Node.js (for wrangler) and the
[gcloud CLI](https://cloud.google.com/sdk/docs/install) (`brew install --cask gcloud-cli`).

### 1. Log in

```bash
cd worker
npm ci                    # installs the wrangler version pinned in package-lock.json
npx wrangler login
gcloud auth login
```

### 2. Create the tunnel and the VPC service

```bash
npx wrangler tunnel create pyplayground
# → ID: <TUNNEL_ID>

npx wrangler vpc service create pyplayground-app --type http \
  --tunnel-id <TUNNEL_ID> --ipv4 127.0.0.1 --http-port 8080
# → Created VPC service: <SERVICE_ID>
```

`127.0.0.1:8080` is where the app listens on the VM. `cloudflared` runs on the same machine,
so the address is local to it.

Put `<SERVICE_ID>` in [`worker/wrangler.jsonc`](../worker/wrangler.jsonc) under `vpc_services`.

### 3. Create the VM

```bash
PROJECT=pyplayground-$(openssl rand -hex 3)        # project IDs are global, so add a suffix
gcloud projects create $PROJECT --name=PyPlayground
gcloud billing accounts list                       # → <BILLING_ACCOUNT_ID>
gcloud billing projects link $PROJECT --billing-account=<BILLING_ACCOUNT_ID>
gcloud config set project $PROJECT
gcloud services enable compute.googleapis.com

gcloud compute instances create pyplayground \
  --zone=us-central1-a --machine-type=e2-micro \
  --image-family=debian-13 --image-project=debian-cloud \
  --boot-disk-size=30GB --boot-disk-type=pd-standard \
  --network-tier=STANDARD
```

Stay inside the [free tier](https://cloud.google.com/free/docs/free-cloud-features#compute):
`e2-micro`, one of `us-west1`, `us-central1` or `us-east1`, and at most 30 GB of
**standard** persistent disk (`pd-standard`; the default `pd-balanced` is billed).

The VM needs no inbound ports: visitors arrive through the tunnel. The default network allows
SSH (used by `gcloud compute ssh`); the default RDP rule is unused and can go:
`gcloud compute firewall-rules delete default-allow-rdp`.

### 4. Set up the VM

[`deploy/gcp/setup-vm.sh`](../deploy/gcp/setup-vm.sh) installs Docker Engine and the compose
plugin and cloudflared, adds 2 GB of swap (the VM has 1 GB of RAM; the sandboxes can't use the
swap), caps Docker's log size, and clones the repo into `/opt/pyplayground`. It's safe to run
again.

```bash
gcloud compute scp deploy/gcp/setup-vm.sh pyplayground:/tmp/ --zone=us-central1-a
gcloud compute ssh pyplayground --zone=us-central1-a --command='sudo bash /tmp/setup-vm.sh'
```

### 5. Run cloudflared on the VM

Get the tunnel token: Cloudflare dashboard → **Networking** → **Tunnels** → `pyplayground` →
**Add a replica**. The token is the long `eyJ…` value in the install command. Keep it secret.

```bash
gcloud compute ssh pyplayground --zone=us-central1-a
sudo cloudflared service install <TOKEN>      # systemd service, started at boot
```

`npx wrangler tunnel info pyplayground` should now show `Status: healthy`.

Only one machine should run a connector for this tunnel. Cloudflare sends each request to the
nearest connector, so two hosts would each get part of the traffic, with two different
databases.

### 6. Deploy the Worker

```bash
npx wrangler deploy
# → https://pyplayground.<subdomain>.workers.dev
```

Until the app is running, the Worker answers `503` "PyPlayground is offline".

### 7. Create a GitHub OAuth app for production

A GitHub OAuth app has a single callback URL, so production needs its own app (keep the
localhost one for development). At <https://github.com/settings/developers> → **New OAuth App**:

| Field | Value |
|---|---|
| Homepage URL | `https://pyplayground.<subdomain>.workers.dev` |
| Authorization callback URL | `https://pyplayground.<subdomain>.workers.dev/auth/github/callback` |

Then generate a client secret.

### 8. Fill in `.env.production` and copy it to the VM

```bash
cp .env.production.example .env.production
chmod 600 .env.production
```

| Setting | Value |
|---|---|
| `PUBLIC_URL` | The Worker's URL from step 6 |
| `CLIENT_IP_HEADER` | `X-Client-IP` (already set) |
| `JWT_SECRET` | `openssl rand -hex 32` |
| `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET` | From step 7 |

`.env.production` is gitignored. Never commit it.

```bash
gcloud compute scp .env.production pyplayground:/opt/pyplayground/ --zone=us-central1-a
gcloud compute ssh pyplayground --zone=us-central1-a --command='chmod 600 /opt/pyplayground/.env.production'
```

### 9. Start the app

On the VM, in `/opt/pyplayground`:

```bash
docker compose up -d --build      # the first build on an e2-micro takes about 15 minutes
docker compose ps                 # app should be "healthy"
```

The setup script wrote `/opt/pyplayground/.env` with `DOCKER_GID`, so the app joins the
`docker` group to use the socket. To skip the slow build, build on your computer instead:
see [Deploying a new version](#deploying-a-new-version).

### 10. Check it

```bash
URL=https://pyplayground.<subdomain>.workers.dev
curl -s $URL/healthz                  # {"status":"ok"}
curl -s $URL/api/config               # {"serverExecution":true}
curl -s -X POST $URL/api/execute -H 'Content-Type: application/json' \
  -d '{"code":"print(6 * 7)"}'        # {"stdout":"42\n",...}
```

Then open the URL, run code in both modes, and sign in with GitHub.

## Deploying a new version

The VM is small, so building there is slow (about 15 minutes). Building on your computer for
`linux/amd64` and copying the image over takes about 2 minutes:

```bash
docker buildx build --platform linux/amd64 -t pyplayground:deploy --load .
docker save pyplayground:deploy | gzip | \
  gcloud compute ssh pyplayground --zone=us-central1-a \
  --command='gunzip | docker load && docker tag pyplayground:deploy pyplayground:latest'
gcloud compute ssh pyplayground --zone=us-central1-a \
  --command='cd /opt/pyplayground && git pull && docker compose up -d --no-build'
```

The `deploy` tag keeps your computer's own `pyplayground:latest` (for its architecture)
untouched. `git pull` keeps the compose file on the VM in step with the image. Or build on the VM:
`git pull && docker compose up -d --build`.

## Moving the site to another host

To move the database, stop the old app before copying so SQLite is consistent, and copy the
file into the new volume owned by the container's `app` user:

```bash
# On the old host
docker compose stop app
docker compose cp app:/data ./migrate

# On the new host (after copying migrate/playground.db to /tmp)
docker volume create pyplayground_app-data
UIDGID=$(docker run --rm --entrypoint sh pyplayground:latest -c 'echo $(id -u app):$(id -g app)')
docker run --rm -v pyplayground_app-data:/data -v /tmp/playground.db:/src.db:ro alpine \
  sh -c "cp /src.db /data/playground.db && chown -R $UIDGID /data"
docker compose up -d
```

Then install cloudflared on the new host (step 5) and remove it from the old one
(`sudo cloudflared service uninstall`), so only one connector is left.

## Day-to-day

Commands marked *VM* run in `/opt/pyplayground` on the VM
(`gcloud compute ssh pyplayground --zone=us-central1-a`).

| Task | Command |
|---|---|
| SSH into the VM | `gcloud compute ssh pyplayground --zone=us-central1-a` |
| Deploy a new version of the app | See [Deploying a new version](#deploying-a-new-version) |
| Deploy a new version of the Worker | `cd worker && npx wrangler deploy` |
| App logs (*VM*) | `docker compose logs -f app` |
| Tunnel logs (*VM*) | `sudo journalctl -u cloudflared -f` |
| Tunnel status | `cd worker && npx wrangler tunnel info pyplayground` |
| Worker logs | `cd worker && npx wrangler tail` |
| Take the site offline (*VM*) | `docker compose down` (data is kept in the `app-data` volume) |
| Back up the database (*VM*) | `docker compose stop app && docker compose cp app:/data ./backup-$(date +%F) && docker compose start app` |
| Copy a backup to your computer | `gcloud compute scp --recurse pyplayground:/opt/pyplayground/backup-<date> . --zone=us-central1-a` |
| Stop / start the VM | `gcloud compute instances stop pyplayground --zone=us-central1-a` (or `start`) |

The backup stops the app briefly because SQLite runs in WAL mode: copying the files while it
writes could produce an inconsistent copy.

Docker and cloudflared start at boot and the app uses `restart: unless-stopped`, so a VM
restart brings the site back on its own.

## Costs

The free tier covers one `e2-micro` VM, 30 GB of standard disk and some outbound traffic each
month in the regions above. The VM's external IPv4 address (needed for outbound connections to
Cloudflare, Docker Hub and GitHub) may be billed at a few dollars a month despite the free-tier
wording; check **Billing → Reports** grouped by SKU after a few days. Set a budget alert at
**Billing → Budgets & alerts** to hear about any charge early.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| "PyPlayground is offline" | The VM is stopped, the app isn't running (`docker compose ps`), or `cloudflared` isn't connected (`wrangler tunnel info pyplayground`, `journalctl -u cloudflared`) |
| Some requests work and others get 503 | A second connector (an old host) is still running for the tunnel; uninstall cloudflared there |
| Sign-in fails with "redirect_uri is not associated" | The OAuth app's callback URL doesn't match `PUBLIC_URL` + `/auth/github/callback` |
| 404 on `/auth/github/login` | `GITHUB_CLIENT_ID` or `GITHUB_CLIENT_SECRET` missing; the app logs a warning at startup |
| No Server option in the toggle | The app can't reach Docker: check the socket mount, `DOCKER_GID` in `.env`, and `docker compose logs app` |
| Everyone shares one rate limit | `CLIENT_IP_HEADER` isn't `X-Client-IP`, so every request counts as the tunnel's address |
| Build on the VM is killed or hangs | Out of memory: check the swap is on (`swapon --show`), or build on your computer instead |

## Removing everything

```bash
gcloud projects delete <PROJECT>           # deletes the VM, its disk and the database
cd worker
npx wrangler delete pyplayground
npx wrangler vpc service delete <SERVICE_ID>
npx wrangler tunnel delete pyplayground
```
