#!/usr/bin/env bash
set -euo pipefail
set +H  # disable history expansion (warn/err use !)

# =============================================================================
# rlark Quick Start Deployment Script
# Deploys rlark control plane in Docker Compose and data plane agents in kind.
# =============================================================================

CLUSTER_COUNT="${CLUSTER_COUNT:-2}"
KIND_IMAGE="${KIND_IMAGE:-kindest/node:v1.31.0}"
# Runtime scratch files live under $HOME by default so Docker Desktop on macOS
# can bind-mount the generated config files (it shares $HOME, not /tmp).
RUNTIME_DIR="${RLARK_RUNTIME_DIR:-$HOME/.rlark/quickstart}"
# Go module proxy and checksum settings passed to image builds, so builds work
# behind restricted networks (defaults use the public mirror).
GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
GOSUMDB="${GOSUMDB:-sum.golang.org}"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/../../../.." && pwd)"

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

# App images built locally and pushed to the registry.
IMAGE="localhost:5555/rlark:latest"
GATEWAY_IMAGE="localhost:5555/rlark-gateway:latest"

# =============================================================================
# Step 0: Prerequisites
# =============================================================================
log "Step 0: Checking prerequisites..."
[ -f "$PROJECT_ROOT/api/go.mod" ] && [ -f "$PROJECT_ROOT/apps/rlark/Makefile" ] || \
  err "Run this script from inside a clone of the RLark repository. Clone https://github.com/RLinf/RLark and run it from apps/rlark/docs/examples/."
command -v docker  >/dev/null 2>&1 || err "docker is required"
command -v kind    >/dev/null 2>&1 || err "kind is required"
command -v kubectl >/dev/null 2>&1 || err "kubectl is required"
command -v jq      >/dev/null 2>&1 || err "jq is required"
command -v curl    >/dev/null 2>&1 || err "curl is required"
command -v python3 >/dev/null 2>&1 || err "python3 is required"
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
for i in $(seq 1 $CLUSTER_COUNT); do
  kind delete cluster --name "rlark-data-$i" 2>/dev/null || true
done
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
log "Step 3: Building and pushing Docker images..."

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
# Step 4: Ensure kind node image
# =============================================================================
log "Step 4: Ensuring kind node image is available..."
if docker image inspect "$KIND_IMAGE" &>/dev/null; then
  ok "Kind node image already present: $KIND_IMAGE"
elif docker pull "$KIND_IMAGE" 2>/dev/null; then
  ok "Pulled $KIND_IMAGE from Docker Hub"
elif docker pull "docker.m.daocloud.io/$KIND_IMAGE" 2>/dev/null; then
  docker tag "docker.m.daocloud.io/$KIND_IMAGE" "$KIND_IMAGE"
  docker rmi "docker.m.daocloud.io/$KIND_IMAGE" 2>/dev/null
  ok "Pulled $KIND_IMAGE via mirror"
else
  err "Cannot pull $KIND_IMAGE. Please manually pull: docker pull $KIND_IMAGE"
fi

# =============================================================================
# Step 5: Start kcp and PostgreSQL
# =============================================================================
log "Step 5: Starting kcp and PostgreSQL..."
KCP_IMAGE="${KCP_IMAGE:-}" POSTGRES_IMAGE="${POSTGRES_IMAGE:-}" \
docker compose -f "$SCRIPT_DIR/docker-compose.yml" up -d kcp postgresql
log "Waiting for kcp to be healthy..."
for i in $(seq 1 60); do
  if docker inspect kcp --format='{{.State.Health.Status}}' 2>/dev/null | grep -q healthy; then
    break
  fi
  sleep 2
done
docker inspect kcp --format='{{.State.Health.Status}}' 2>/dev/null | grep -q healthy || err "kcp failed to start"
ok "kcp and PostgreSQL are running"

# =============================================================================
# Step 6: Configure kubeconfig
# =============================================================================
log "Step 6: Configuring kubeconfig..."

docker cp kcp:/.kcp/admin.kubeconfig "$RUNTIME_DIR/kcp-raw.kubeconfig"

# Docker-internal kubeconfig (shard-admin + root cluster for full permissions)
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

# User-facing kubeconfig (localhost)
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
# Add root-shard context for CRD install (shard-admin has elevated permissions)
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

# Install CRDs: regenerate with maxDescLen=0 to fit kcp's 256KB annotation limit,
# then install from the runtime directory to avoid modifying committed CRD files.
# Use the pinned generator from api/bin instead of whatever sits in GOPATH/bin,
# so these CRDs match the committed manifests.
log "Installing pinned controller-gen..."
make -C "$PROJECT_ROOT/api" controller-gen
CONTROLLER_GEN="$(make -s -C "$PROJECT_ROOT/api" print-controller-gen)"
log "Regenerating CRDs for kcp (maxDescLen=0)..."
"$CONTROLLER_GEN" crd:maxDescLen=0,allowDangerousTypes=true \
  paths="$PROJECT_ROOT/api/rlark.io/..." \
  output:crd:artifacts:config="$CRD_DIR"
kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root-shard \
  apply -f "$CRD_DIR/" --validate=false
# The controller manager builds field indexes for these kinds at startup and
# exits if a CRD is not yet served, so block until the API server accepts them.
kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root-shard \
  wait --for=condition=Established --timeout=120s \
  -f "$CRD_DIR/"

# Local quickstart credentials. Production installs use rlarkadm-generated
# random credentials and must not reuse these ephemeral values.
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
# Step 7: Start control plane
# =============================================================================
log "Step 7: Starting control plane..."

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
# Gateway is serving and yields the token used by the rest of this script.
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

gateway_curl() {
  curl -fsS --connect-timeout 5 --max-time 30 \
    -H "Authorization: Bearer $RLARK_TOKEN" "$@"
}

ok "Control plane is running"

# =============================================================================
# Step 8: Create kind clusters
# =============================================================================
log "Step 8: Creating kind clusters..."

cat > "$RUNTIME_DIR/kind-config.yaml" << KEOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
- |-
  [plugins."io.containerd.grpc.v1.cri".registry.mirrors."localhost:5555"]
    endpoint = ["http://${REGISTRY_IP}:5000"]
KEOF

COMPOSE_NETWORK=$(docker inspect kcp -f '{{range $k,$v := .NetworkSettings.Networks}}{{$k}}{{end}}')

# Create kind clusters in parallel
for i in $(seq 1 $CLUSTER_COUNT); do
  CLUSTER_NAME="rlark-data-$i"
  if kind get clusters 2>/dev/null | grep -q "$CLUSTER_NAME"; then
    warn "Cluster '$CLUSTER_NAME' already exists"
  else
    kind create cluster --name "$CLUSTER_NAME" --image "$KIND_IMAGE" --config "$RUNTIME_DIR/kind-config.yaml" &
  fi
done
wait

# Extract kubeconfigs and connect networks
for i in $(seq 1 $CLUSTER_COUNT); do
  CLUSTER_NAME="rlark-data-$i"
  kind get kubeconfig --name "$CLUSTER_NAME" > "$RUNTIME_DIR/kind-kubeconfig-$i"
  docker network connect "$COMPOSE_NETWORK" "${CLUSTER_NAME}-control-plane" 2>/dev/null || true
done

# Connect registry to kind network so nodes can pull images
docker network connect kind local-registry 2>/dev/null || true
# Also connect kind nodes to bridge network (registry may be on bridge)
docker network connect bridge rlark-data-1-control-plane 2>/dev/null || true
docker network connect bridge rlark-data-2-control-plane 2>/dev/null || true

ok "All $CLUSTER_COUNT kind cluster(s) ready"

# =============================================================================
# Step 9: Deploy Agents
# =============================================================================
log "Step 9: Deploying Agents..."

# Request agent certificates sequentially (to avoid gateway race conditions)
for i in $(seq 1 $CLUSTER_COUNT); do
  CID="agent-my-cluster-$i"
  jq -n --arg cluster_id "$CID" '{cluster_id:$cluster_id}' | \
    gateway_curl -X POST "http://localhost:9000/api/v1/certificates/agent" \
      -H "Content-Type: application/json" \
      --data-binary @- > "$RUNTIME_DIR/agent-cert-$i.json" || \
    err "Agent certificate request failed for $CID"
  jq -e 'all(.ca_cert, .agent_cert, .agent_key; type == "string" and length > 0)' \
    "$RUNTIME_DIR/agent-cert-$i.json" >/dev/null || err "Incomplete agent certificate response for $CID"
  jq -r .ca_cert "$RUNTIME_DIR/agent-cert-$i.json" > "$RUNTIME_DIR/ca-$i.pem"
  jq -r .agent_cert "$RUNTIME_DIR/agent-cert-$i.json" > "$RUNTIME_DIR/cert-$i.pem"
  jq -r .agent_key "$RUNTIME_DIR/agent-cert-$i.json" > "$RUNTIME_DIR/key-$i.pem"
done

# Deploy agents in parallel
deploy_agent() {
  local i=$1
  local KC="$RUNTIME_DIR/kind-kubeconfig-$i"
  local CID="agent-my-cluster-$i"

  kubectl --kubeconfig "$KC" create namespace rlark-system 2>/dev/null || true
  kubectl --kubeconfig "$KC" create configmap kcp-kubeconfig \
    -n rlark-system --from-file=kubeconfig.yaml="$RUNTIME_DIR/kcp-kubeconfig.yaml" \
    --dry-run=client -o yaml | kubectl --kubeconfig "$KC" apply -f -

  kubectl --kubeconfig "$KC" create secret generic agent-certs -n rlark-system \
    --from-file=ca-cert.pem="$RUNTIME_DIR/ca-$i.pem" \
    --from-file=cert.pem="$RUNTIME_DIR/cert-$i.pem" \
    --from-file=key.pem="$RUNTIME_DIR/key-$i.pem" \
    --dry-run=client -o yaml | kubectl --kubeconfig "$KC" apply -f -

  kubectl --kubeconfig "$KC" apply -f "$SCRIPT_DIR/agent-rbac.yaml"
  sed "s|\${IMAGE}|$IMAGE|g" "$SCRIPT_DIR/agent-deploy.yaml" | kubectl --kubeconfig "$KC" apply -f -

  NODE_NAME=$(kubectl --kubeconfig "$KC" get nodes -o jsonpath='{.items[0].metadata.name}')
  # The Agent only reports Nodes opted in with rlark.io/enabled=true, and the
  # node Agent DaemonSet selects the same label, so apply it before waiting.
  kubectl --kubeconfig "$KC" label node "$NODE_NAME" \
    "rlark.io/enabled=true" "rlark.io/cluster-id=rlark-${CID}" --overwrite || \
    err "Failed to label node $NODE_NAME in cluster $i"

  kubectl --kubeconfig "$KC" rollout status \
    deployment/rlark-agent -n rlark-system --timeout=120s >/dev/null || \
    err "Agent $i deployment did not become ready"
  # The node Agent owns the node-heartbeat Lease; Nodes stay Offline without it.
  kubectl --kubeconfig "$KC" rollout status \
    daemonset/rlark-agent-node -n rlark-system --timeout=180s >/dev/null || \
    err "Node agent $i daemonset did not become ready"

  echo -e "\033[1;32m[$(date +%H:%M:%S)] ✓\033[0m Agent $i deployed"
}
export -f deploy_agent err
export SCRIPT_DIR IMAGE RUNTIME_DIR

for i in $(seq 1 $CLUSTER_COUNT); do
  deploy_agent "$i" &
done
wait

# =============================================================================
# Step 10: Verify nodes
# =============================================================================
# Verify the exact kind Node instance before granting its name. A binding
# cannot distinguish Nodes with the same name in different clusters.
ensure_default_grant() {
  local node="$1" url="http://localhost:9000/api/v1/tenants/default/usage-bindings"
  local bindings
  bindings=$(gateway_curl "$url") || err "Cannot read default tenant grants"
  jq -e '.items | type == "array"' <<<"$bindings" >/dev/null || err "Invalid default tenant grants"
  if ! jq -e --arg node "$node" 'any(.items[]; .resourceKind == "Node" and .resourceName == $node)' \
      <<<"$bindings" >/dev/null; then
    # Re-read even after a failed POST. The server may have committed it.
    jq -n --arg node "$node" '{resourceKind:"Node",resourceName:$node,
      bindingType:"exclusive",allowedOperations:["use","schedule"]}' | \
      gateway_curl -X POST "$url" -H 'Content-Type: application/json' --data-binary @- >/dev/null || \
      warn "Checking allocation after an uncertain response for $node"
    bindings=$(gateway_curl "$url") || err "Cannot confirm allocation for $node"
  fi
  jq -e --arg node "$node" 'any(.items[];
    .tenantId == "default" and .resourceKind == "Node" and .resourceName == $node
    and .bindingType == "exclusive" and .expiresAt == null
    and (.allowedOperations | index("schedule") != null))' <<<"$bindings" >/dev/null || \
    err "No exclusive default tenant scheduling grant for $node. Check node assignments."
}

log "Step 10: Verifying node registration and default tenant allocations..."
for i in $(seq 1 "$CLUSTER_COUNT"); do
  CID="rlark-agent-my-cluster-$i"
  NATIVE=$(kubectl --kubeconfig "$RUNTIME_DIR/kind-kubeconfig-$i" get nodes -o json)
  NODE_NAME=$(jq -er '.items | select(length == 1) | .[0].metadata.name | strings | select(length > 0)' <<<"$NATIVE") || \
    err "Expected one kind Node for $CID"
  NODE_UID=$(jq -er '.items[0].metadata.uid | strings | select(length > 0)' <<<"$NATIVE") || \
    err "Missing kind Node UID for $CID"
  for attempt in $(seq 1 30); do
    if gateway_curl "http://localhost:9000/api/v1/rlinf.io/v1alpha1/nodes" | \
      jq -e --arg cid "$CID" --arg node "$NODE_NAME" --arg uid "$NODE_UID" '
        [.items[] | select(.metadata.name == $node)] |
        length == 1 and .[0].metadata.namespace == $cid and .[0].metadata.deletionTimestamp == null
        and .[0].status.kubernetesNodeUID == $uid
        and .[0].status.observedNodeLabels["rlark.io/cluster-id"] == $cid' >/dev/null; then
      break
    fi
    [ "$attempt" -lt 30 ] || err "Cannot verify a unique registered Node for $CID"
    sleep 2
  done
  ensure_default_grant "$NODE_NAME"
  ok "Verified $NODE_NAME in $CID and its default tenant scheduling grant"
done

# =============================================================================
# Step 11: Create workspace, domain, and cross-cluster test Job
# =============================================================================
if [ "$CLUSTER_COUNT" -ge 2 ]; then
  log "Step 11: Creating cross-cluster test resources..."

  # Create workspace for each agent
  for i in $(seq 1 $CLUSTER_COUNT); do
    kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root create -f - <<EOF
apiVersion: tenancy.kcp.io/v1alpha1
kind: Workspace
metadata:
  name: rlark-agent-my-cluster-$i
EOF
  done
  sleep 5

  # Create namespace for each agent in root workspace (agent's cache namespace)
  for i in $(seq 1 $CLUSTER_COUNT); do
    kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root \
      create namespace rlark-agent-my-cluster-$i 2>/dev/null || true
  done

  # Create Domain
  kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root apply -f "$SCRIPT_DIR/domain.yaml"

  # Create Jobs (controller-manager will create Tasks from them)
  kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root apply -f "$SCRIPT_DIR/cross-cluster-ping.yaml"

  # Wait for controller-manager to create one Task in each agent namespace.
  log "Waiting for controller-manager to create Tasks..."
  for attempt in $(seq 1 30); do
    SERVER_TASK=$(kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root \
      get task cross-cluster-server-app -n rlark-agent-my-cluster-1 --ignore-not-found -o name 2>/dev/null)
    CLIENT_TASK=$(kubectl --kubeconfig "$RUNTIME_DIR/admin.kubeconfig" --context root \
      get task cross-cluster-client-app -n rlark-agent-my-cluster-2 --ignore-not-found -o name 2>/dev/null)
    [ -n "$SERVER_TASK" ] && [ -n "$CLIENT_TASK" ] && break
    sleep 2
  done
  [ -n "${SERVER_TASK:-}" ] && [ -n "${CLIENT_TASK:-}" ] || \
    err "Controller-manager did not create Tasks in the agent namespaces"

  log "Waiting for Task pods..."
  # The Agent creates the Deployment shortly after the Task appears, and
  # "rollout status" fails immediately on a missing object, so wait for it.
  wait_for_workload() {
    local kubeconfig=$1 name=$2
    for _ in $(seq 1 60); do
      if [ -n "$(kubectl --kubeconfig "$kubeconfig" get deployment "$name" \
        -n ns-default --ignore-not-found -o name 2>/dev/null)" ]; then
        return 0
      fi
      sleep 2
    done
    return 1
  }
  wait_for_workload "$RUNTIME_DIR/kind-kubeconfig-1" cross-cluster-server-app || \
    err "Agent did not create the server Deployment"
  wait_for_workload "$RUNTIME_DIR/kind-kubeconfig-2" cross-cluster-client-app || \
    err "Agent did not create the client Deployment"
  # The Ray image is large and the Ray head start plus readiness check adds
  # startup time on top of the image pull, so allow a generous timeout.
  kubectl --kubeconfig "$RUNTIME_DIR/kind-kubeconfig-1" rollout status \
    deployment/cross-cluster-server-app -n ns-default --timeout=600s >/dev/null || \
    err "Server workload did not become ready"
  kubectl --kubeconfig "$RUNTIME_DIR/kind-kubeconfig-2" rollout status \
    deployment/cross-cluster-client-app -n ns-default --timeout=600s >/dev/null || \
    err "Client workload did not become ready"

  ok "Cross-cluster test workloads are ready"

  # =============================================================================
  # Step 12: Verify cross-cluster network connectivity
  # =============================================================================
  log "Step 12: Verifying cross-cluster network connectivity..."

  SERVER_POD=$(kubectl --kubeconfig "$RUNTIME_DIR/kind-kubeconfig-1" get pods -n ns-default \
    -l app=cross-cluster-server-app -o jsonpath='{.items[0].metadata.name}')
  log "Server pod: $SERVER_POD"

  # The Ray head runs the HTTP server only after its readiness check, and the
  # sidecar syncs peer names into /etc/hosts periodically, so retry.
  RESULT=""
  for _ in $(seq 1 30); do
    RESULT=$(kubectl --kubeconfig "$RUNTIME_DIR/kind-kubeconfig-2" exec -n ns-default \
      deploy/cross-cluster-client-app -c main -- \
      python -c "import urllib.request; print(urllib.request.urlopen('http://${SERVER_POD}.rlark-domain:8000/', timeout=5).read().decode())" 2>&1) || true
    echo "$RESULT" | grep -q "hello from server" && break
    sleep 5
  done

  echo "--- Cross-cluster test result ---"
  echo "$RESULT"

  if echo "$RESULT" | grep -q "hello from server"; then
    ok "Cross-cluster network connectivity verified!"
  else
    err "Cross-cluster connectivity test failed: unexpected response"
  fi
fi

# =============================================================================
# Final: Print summary
# =============================================================================
echo ""
echo "=============================================="
ok "Deployment complete!"
echo ""
echo "Architecture:"
echo "  Docker Compose:"
echo "    ├── local-registry :5555"
echo "    ├── kcp            :6443"
echo "    ├── postgresql     :5432"
echo "    ├── rlark-server   :8443 + :2222"
echo "    ├── rlark-gateway  :9000"
echo "    └── rlark-controller-manager"
for i in $(seq 1 $CLUSTER_COUNT); do
echo "  kind (rlark-data-$i):"
echo "    └── rlark-agent"
done
echo ""
echo "Web UI credentials (local quickstart only):"
echo "  admin / $ADMIN_PASSWORD"
echo "  user  / $USER_PASSWORD"
echo ""
echo "Kubeconfigs:"
echo "  kcp:  $RUNTIME_DIR/admin.kubeconfig"
for i in $(seq 1 $CLUSTER_COUNT); do
echo "  cluster-$i: $RUNTIME_DIR/kind-kubeconfig-$i"
done
echo ""
echo "Cleanup:"
echo "  docker compose -f $SCRIPT_DIR/docker-compose.yml down"
for i in $(seq 1 $CLUSTER_COUNT); do
echo "  kind delete cluster --name rlark-data-$i"
done
echo "  docker rm -f local-registry"
