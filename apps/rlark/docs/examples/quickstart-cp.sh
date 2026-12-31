#!/usr/bin/env bash
set -euo pipefail
set +H  # disable history expansion (warn/err use !)

# =============================================================================
# rlark UI-based Quick Start — Control Plane
# Starts the control plane (kcp, postgresql, rlark-server, rlark-gateway,
# rlark-controller-manager) and the UI dev server.
#
# Usage:
#   bash quickstart-cp.sh              # start control plane + UI
#   bash quickstart-cp.sh --no-ui      # start control plane only
# =============================================================================

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/../../../.." && pwd)"
# Runtime scratch files live under $HOME by default so Docker Desktop on macOS
# can bind-mount the generated config files (it shares $HOME, not /tmp).
RUNTIME_DIR="${RLARK_RUNTIME_DIR:-$HOME/.rlark/quickstart}"
# Go module proxy and checksum settings passed to image builds, so builds work
# behind restricted networks (defaults use the public mirror).
GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
GOSUMDB="${GOSUMDB:-sum.golang.org}"
START_UI=true

while [[ $# -gt 0 ]]; do
  case "$1" in
    --no-ui) START_UI=false; shift ;;
    *) echo "Usage: $0 [--no-ui]"; exit 1 ;;
  esac
done

log()  { echo -e "\033[1;34m[$(date +%H:%M:%S)]\033[0m $*"; }
ok()   { echo -e "\033[1;32m[$(date +%H:%M:%S)] ✓\033[0m $*"; }
warn() { echo -e "\033[1;33m[$(date +%H:%M:%S)] !\033[0m $*"; }
err()  { echo -e "\033[1;31m[$(date +%H:%M:%S)] ✗\033[0m $*"; exit 1; }

# Docker 29 dropped the legacy top-level NetworkSettings.IPAddress field, so
# "-f '{{.NetworkSettings.IPAddress}}'" aborts with a template parsing error.
# Read the address from the per-network map, which works on every version.
container_ip() {
  docker inspect "$1" \
    -f '{{range .NetworkSettings.Networks}}{{if .IPAddress}}{{.IPAddress}}{{end}}{{end}}' 2>/dev/null
}

IMAGE="localhost:5555/rlark:latest"
GATEWAY_IMAGE="localhost:5555/rlark-gateway:latest"

# =============================================================================
# Step 0: Prerequisites
# =============================================================================
log "Step 0: Checking prerequisites..."
[ -f "$PROJECT_ROOT/api/go.mod" ] && [ -f "$PROJECT_ROOT/apps/rlark/Makefile" ] || \
  err "Run this script from inside a clone of the RLark repository. Clone https://github.com/RLinf/RLark and run it from apps/rlark/docs/examples/."
command -v docker  >/dev/null 2>&1 || err "docker is required"
command -v kubectl >/dev/null 2>&1 || err "kubectl is required"
command -v jq      >/dev/null 2>&1 || err "jq is required"
command -v curl    >/dev/null 2>&1 || err "curl is required"
command -v python3 >/dev/null 2>&1 || err "python3 is required"
if $START_UI; then
  command -v node >/dev/null 2>&1 || err "node is required (install Node.js or use --no-ui)"
fi
python3 -c 'import yaml' || err "PyYAML is required"
docker compose version >/dev/null || err "Docker Compose is required"
docker info >/dev/null || err "Docker is not running"
ok "All prerequisites satisfied"

# =============================================================================
# Step 1: Create runtime directories
# =============================================================================
log "Step 1: Creating runtime directories..."
umask 077
RUNTIME_DIR=$(python3 "$SCRIPT_DIR/quickstart-runtime.py" "$RUNTIME_DIR")
CRD_DIR=$(mktemp -d "$RUNTIME_DIR/crds.XXXXXXXX")
ok "Directories created: $RUNTIME_DIR"

# =============================================================================
# Cleanup previous run
# =============================================================================
log "Cleaning up previous run (if any)..."
docker compose -f "$SCRIPT_DIR/docker-compose.yml" down -v 2>/dev/null || true
docker rm -f local-registry 2>/dev/null || true
ok "Cleanup complete"

# =============================================================================
# Step 2: Start local registry
# =============================================================================
log "Step 2: Starting local Docker registry..."
docker rm -f local-registry 2>/dev/null || true
if ! docker pull registry:2 2>/dev/null; then
  if docker pull docker.m.daocloud.io/library/registry:2 2>/dev/null; then
    docker tag docker.m.daocloud.io/library/registry:2 registry:2
    docker rmi docker.m.daocloud.io/library/registry:2 2>/dev/null
  fi
fi
docker run -d --name local-registry --restart=always -p 5555:5000 registry:2
REGISTRY_IP=$(container_ip local-registry)
[ -n "$REGISTRY_IP" ] || err "Cannot determine the local registry IP address"
ok "Local registry: localhost:5555 (IP: $REGISTRY_IP)"

# =============================================================================
# Step 3: Build and push images
# =============================================================================
log "Step 3: Building and pushing core and Gateway app images..."
cd "$PROJECT_ROOT/apps/rlark"
mkdir -p "$RUNTIME_DIR/rlark-bin"

# Pull busybox for sample workloads (try Docker Hub, then mirror).
if ! docker pull busybox:latest 2>/dev/null; then
  if ! docker pull docker.m.daocloud.io/library/busybox:latest 2>/dev/null; then
    warn "Cannot pull busybox, using local copy"
  else
    docker tag docker.m.daocloud.io/library/busybox:latest busybox:latest
    docker rmi docker.m.daocloud.io/library/busybox:latest 2>/dev/null
  fi
fi
docker image inspect busybox:latest >/dev/null 2>&1 || \
  err "busybox:latest is required for the sample workloads"
docker tag busybox:latest localhost:5555/busybox:latest 2>/dev/null || true
docker push localhost:5555/busybox:latest 2>/dev/null || warn "Cannot push busybox"

# Pull the Ray image used by the sample workloads. The Kubernetes runtime only
# supports the "rlinf.io/ray" workload and replaces the main container command
# with "rlark-tools ray-launcher", so a workload image must ship the Ray CLI,
# bash and python. These tags are single-architecture, so pick by host arch.
RAY_VERSION="${RAY_VERSION:-2.9.0}"
case "$(uname -m)" in
  arm64|aarch64) RAY_TAG="${RAY_VERSION}-py310-aarch64" ;;
  *)             RAY_TAG="${RAY_VERSION}-py310" ;;
esac
if ! docker image inspect "rayproject/ray:$RAY_TAG" >/dev/null 2>&1; then
  log "Pulling rayproject/ray:$RAY_TAG (large image, this takes a while)..."
  if ! docker pull "rayproject/ray:$RAY_TAG" 2>/dev/null; then
    docker pull "docker.m.daocloud.io/rayproject/ray:$RAY_TAG" || \
      err "Cannot pull rayproject/ray:$RAY_TAG"
    docker tag "docker.m.daocloud.io/rayproject/ray:$RAY_TAG" "rayproject/ray:$RAY_TAG"
    docker rmi "docker.m.daocloud.io/rayproject/ray:$RAY_TAG" 2>/dev/null
  fi
fi
docker tag "rayproject/ray:$RAY_TAG" localhost:5555/ray:quickstart
docker push localhost:5555/ray:quickstart || \
  err "Cannot push the Ray workload image to the local registry"

case "$(uname -m)" in
  arm64|aarch64) IMAGE_PLATFORM=linux/arm64 ;;
  *) IMAGE_PLATFORM=linux/amd64 ;;
esac
make docker-push REGISTRY=localhost:5555 IMAGE_TAG=latest BUILDX_PLATFORMS="$IMAGE_PLATFORM" \
  GOPROXY="$GOPROXY" GOSUMDB="$GOSUMDB"
make -C ../rlark-gateway docker-push REGISTRY=localhost:5555 IMAGE_TAG=latest BUILDX_PLATFORMS="$IMAGE_PLATFORM" \
  GOPROXY="$GOPROXY" GOSUMDB="$GOSUMDB"

ok "Images pushed: $IMAGE, $GATEWAY_IMAGE, localhost:5555/busybox:latest, localhost:5555/ray:quickstart"

# =============================================================================
# Step 4: Start kcp and PostgreSQL
# =============================================================================
log "Step 4: Starting kcp and PostgreSQL..."
KCP_IMAGE="${KCP_IMAGE:-}" POSTGRES_IMAGE="${POSTGRES_IMAGE:-}" \
docker compose -f "$SCRIPT_DIR/docker-compose.yml" up -d kcp postgresql
log "  kcp and PostgreSQL containers started"
log "Waiting for kcp to be healthy (may take up to 2 min)..."
for i in $(seq 1 60); do
  STATUS=$(docker inspect kcp --format='{{.State.Health.Status}}' 2>/dev/null || echo "starting")
  if [ "$STATUS" = "healthy" ]; then
    log "  kcp healthy after $((i*2))s"
    break
  fi
  log "  kcp status: $STATUS (attempt $i/60, waiting...)"
  sleep 2
done
docker inspect kcp --format='{{.State.Health.Status}}' 2>/dev/null | grep -q healthy || err "kcp failed to start"
ok "kcp and PostgreSQL are running"

# =============================================================================
# Step 5: Configure kubeconfig
# =============================================================================
log "Step 5: Configuring kubeconfig..."

docker cp kcp:/.kcp/admin.kubeconfig "$RUNTIME_DIR/kcp-raw.kubeconfig"

# Docker-internal kubeconfig
python3 -c "
import sys, yaml
from pathlib import Path
root = Path(sys.argv[1])
with open(root / 'kcp-raw.kubeconfig') as f:
    cfg = yaml.safe_load(f)
new_clusters, new_users = [], []
for cluster in cfg.get('clusters', []):
    if cluster['name'] == 'root':
        cluster['cluster']['server'] = 'https://kcp:6443/clusters/root'
        cluster['cluster']['insecure-skip-tls-verify'] = True
        cluster['cluster'].pop('certificate-authority-data', None)
        new_clusters.append(cluster)
for user in cfg.get('users', []):
    if user['name'] == 'shard-admin':
        new_users.append(user)
cfg['clusters'] = new_clusters
cfg['users'] = new_users
cfg['contexts'] = [{'context': {'cluster': 'root', 'user': 'shard-admin'}, 'name': 'root'}]
cfg['current-context'] = 'root'
with open(root / 'kcp-kubeconfig.yaml', 'w') as f:
    yaml.dump(cfg, f)
" "$RUNTIME_DIR"

# User-facing kubeconfig
python3 -c "
import sys, yaml
from pathlib import Path
root = Path(sys.argv[1])
with open(root / 'kcp-raw.kubeconfig') as f:
    cfg = yaml.safe_load(f)
for cluster in cfg.get('clusters', []):
    if cluster['name'] == 'root':
        cluster['cluster']['server'] = 'https://localhost:6443/clusters/root'
    elif cluster['name'] == 'system:admin':
        cluster['cluster']['server'] = 'https://localhost:6443/clusters/system:admin'
    elif cluster['name'] == 'base':
        cluster['cluster']['server'] = 'https://localhost:6443'
    cluster['cluster']['insecure-skip-tls-verify'] = True
    cluster['cluster'].pop('certificate-authority-data', None)
cfg['contexts'].append({
    'context': {'cluster': 'root', 'user': 'shard-admin'},
    'name': 'root-shard'
})
with open(root / 'admin.kubeconfig', 'w') as f:
    yaml.dump(cfg, f)
" "$RUNTIME_DIR"

# Use the same disposable database connections as the Compose example.
install -m 600 "$SCRIPT_DIR/compose-db-config.yaml" "$RUNTIME_DIR/db-config.yaml"
install -m 600 "$SCRIPT_DIR/app-db-config.yaml" "$RUNTIME_DIR/app-db-config.yaml"
install -m 600 "$SCRIPT_DIR/tenant-domain-db.yaml" "$RUNTIME_DIR/tenant-domain-db.yaml"
install -m 600 "$SCRIPT_DIR/node-allocation-db.yaml" "$RUNTIME_DIR/node-allocation-db.yaml"

# Install CRDs
# Use the pinned generator from api/bin instead of whatever sits in GOPATH/bin,
# so these CRDs match the committed manifests.
log "Installing pinned controller-gen..."
make -C "$PROJECT_ROOT/api" controller-gen
CONTROLLER_GEN="$(make -s -C "$PROJECT_ROOT/api" print-controller-gen)"
log "Regenerating CRDs for kcp (maxDescLen=0)..."
"$CONTROLLER_GEN" crd:maxDescLen=0,allowDangerousTypes=true \
  paths="$PROJECT_ROOT/api/rlark.io/..." \
  output:crd:artifacts:config="$CRD_DIR"
log "  CRDs generated to $CRD_DIR"
kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root-shard \
  apply -f "$CRD_DIR/" --validate=false
log "  CRDs installed to kcp"
# The controller manager builds field indexes for these kinds at startup and
# exits if a CRD is not yet served, so block until the API server accepts them.
kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root-shard \
  wait --for=condition=Established --timeout=120s \
  -f "$CRD_DIR/"
log "  CRDs established"

# UI credentials
log "Generating UI credentials..."
ADMIN_PASSWORD=$(python3 -c 'import secrets; print(secrets.token_hex(8))')
USER_PASSWORD=$(python3 -c 'import secrets; print(secrets.token_hex(8))')
# The Gateway refuses to start unless jwt-signing-key holds at least 32 bytes.
JWT_SIGNING_KEY=$(python3 -c 'import secrets; print(secrets.token_hex(32))')
kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root-shard \
  create namespace default --dry-run=client -o yaml 2>/dev/null | \
  kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root-shard apply --validate=false -f - 2>/dev/null || true
kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root-shard \
  delete secret rlark-ui-auth -n default --ignore-not-found 2>/dev/null || true
kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root-shard \
  create secret generic rlark-ui-auth -n default \
  --from-literal="admin-password=$ADMIN_PASSWORD" \
  --from-literal="user-password=$USER_PASSWORD" \
  --from-literal="jwt-signing-key=$JWT_SIGNING_KEY" \
  --validate=false
ok "kubeconfig, DB config, CRDs, and UI credentials ready"

# =============================================================================
# Step 6: Start control plane
# =============================================================================
log "Step 6: Starting control plane..."
KCP_KUBECONFIG="$RUNTIME_DIR/kcp-kubeconfig.yaml" \
DB_CONFIG="$RUNTIME_DIR/db-config.yaml" \
APP_DB_CONFIG="$RUNTIME_DIR/app-db-config.yaml" \
CORE_IMAGE="$IMAGE" GATEWAY_IMAGE="$GATEWAY_IMAGE" \
docker compose -f "$SCRIPT_DIR/docker-compose.yml" up -d --force-recreate rlark-server

log "Waiting for Server to initialize Gateway certificates..."
CERTS_READY=false
for i in $(seq 1 60); do
  ADMIN_CERT=$(kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root-shard \
    get secret rlark-admin-cert -n default \
    -o jsonpath='{.data.client\.crt}' 2>/dev/null || true)
  ADMIN_KEY=$(kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root-shard \
    get secret rlark-admin-cert -n default \
    -o jsonpath='{.data.client\.key}' 2>/dev/null || true)
  TLS_CA=$(kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root-shard \
    get secret rlark-tls-ca -n default \
    -o jsonpath='{.data.ca\.crt}' 2>/dev/null || true)
  if [ -n "$ADMIN_CERT" ] && [ -n "$ADMIN_KEY" ] && [ -n "$TLS_CA" ]; then
    CERTS_READY=true
    break
  fi
  sleep 2
done
$CERTS_READY || err "Server did not initialize Gateway certificates"

KCP_KUBECONFIG="$RUNTIME_DIR/kcp-kubeconfig.yaml" \
DB_CONFIG="$RUNTIME_DIR/db-config.yaml" \
APP_DB_CONFIG="$RUNTIME_DIR/app-db-config.yaml" \
CORE_IMAGE="$IMAGE" GATEWAY_IMAGE="$GATEWAY_IMAGE" \
TENANT_DOMAIN_DB_CONFIG="$RUNTIME_DIR/tenant-domain-db.yaml" \
NODE_ALLOCATION_DB_CONFIG="$RUNTIME_DIR/node-allocation-db.yaml" NODE_ALLOCATION_READER=rlark_node_reader \
docker compose -f "$SCRIPT_DIR/docker-compose.yml" up -d --no-deps --force-recreate rlark-gateway rlark-controller-manager

log "Waiting for Gateway..."
# Every /api/v1 route except the login endpoint requires a JWT, so an anonymous
# probe always returns 401. Log in instead: a successful login proves the
# Gateway is serving and yields a token usable for manual API calls.
# The Gateway runs database migrations and imports default accounts on first
# start, so allow a longer readiness window than a simple HTTP probe would need.
RLARK_TOKEN=""
for i in $(seq 1 90); do
  RLARK_TOKEN=$(jq -n --arg password "$ADMIN_PASSWORD" '{username:"admin",password:$password}' | \
    curl -fsS --connect-timeout 5 --max-time 15 \
      -H 'Content-Type: application/json' --data-binary @- \
      "http://localhost:9000/api/v1/auth/login" 2>/dev/null | \
    jq -er 'select(.role == "admin") | .token | select(type == "string" and length > 0)' 2>/dev/null) || RLARK_TOKEN=""
  [ -n "$RLARK_TOKEN" ] && break
  sleep 2
done
[ -n "$RLARK_TOKEN" ] || err "Gateway failed to become ready (login to http://localhost:9000 did not succeed; check 'docker logs rlark-gateway')"
ok "Control plane is running"

# =============================================================================
# Step 7: Start UI (optional)
# =============================================================================
if $START_UI; then
  log "Step 7: Starting UI dev server..."
  cd "$PROJECT_ROOT/apps/rlark-ui"
  if [ ! -d node_modules ]; then
    log "Installing UI dependencies..."
    npm install
  fi
  log "Starting UI on http://localhost:5173 (press Ctrl+C to stop)..."
  VITE_API_BASE_URL=http://localhost:9000 VITE_DATA_MODE=backend npm run dev
else
  log "Step 7: Skipping UI (--no-ui)"
fi

# =============================================================================
# Final: Print summary
# =============================================================================
echo ""
echo "=============================================="
ok "Control plane ready!"
echo ""
echo "Control plane:"
echo "  kcp:                      localhost:6443"
echo "  rlark-server:             localhost:8443"
echo "  rlark-gateway (REST API): localhost:9000"
if $START_UI; then
echo "  UI (admin console):       http://localhost:5173/admin"
echo "  UI (platform):            http://localhost:5173"
fi
echo ""
echo "Credentials:"
echo "  admin / $ADMIN_PASSWORD"
echo "  user  / $USER_PASSWORD"
echo ""
echo "Kubeconfig: $RUNTIME_DIR/admin.kubeconfig"
echo ""

if $START_UI; then
  echo "Next steps:"
  echo "  1. Open http://localhost:5173/admin and sign in as admin"
  echo "  2. Go to Cluster Management → Create Cluster"
  echo "  3. Enter a cluster name (e.g. my-cluster) and create it"
  echo "  4. Copy the cluster-id from the UI and run: bash quickstart-dp.sh --cluster-id <cluster-id>"
  echo "  5. Return to the UI to create domains and submit jobs"
  echo ""
  echo "Stop:"
  echo "  Press Ctrl+C to stop the UI, then:"
  echo "  docker compose -f $SCRIPT_DIR/docker-compose.yml down"
  echo "  docker rm -f local-registry"
else
  echo "Use the API directly (every /api/v1 route except the login endpoint requires a JWT):"
  echo "  TOKEN=\$(curl -fsS -H 'Content-Type: application/json' \\"
  echo "    -d '{\"username\":\"admin\",\"password\":\"$ADMIN_PASSWORD\"}' \\"
  echo "    http://localhost:9000/api/v1/auth/login | jq -r .token)"
  echo "  curl -fsS -H \"Authorization: Bearer \$TOKEN\" \\"
  echo "    http://localhost:9000/api/v1/rlinf.io/v1alpha1/nodes"
  echo ""
  echo "Stop:"
  echo "  docker compose -f $SCRIPT_DIR/docker-compose.yml down"
fi
echo "  docker rm -f local-registry"
