export const DEFAULT_DOCKER_AGENT_IMAGE = "ghcr.io/rlinf/rlark:latest";
export const DOCKER_NODE_DEPLOYMENT_DIR = "/opt/rlark/agent-node";

export interface DockerNodeDeploymentOptions {
  image?: string;
  enableDockerProbe?: boolean;
}

function resolveImage(options: DockerNodeDeploymentOptions): string {
  const value = (options.image ?? DEFAULT_DOCKER_AGENT_IMAGE).trim();
  if (!value || /[\r\n]/.test(value)) return DEFAULT_DOCKER_AGENT_IMAGE;
  return value;
}

export function buildDockerNodeAgentConfig(
  credential: { server_addr: string },
  options: DockerNodeDeploymentOptions = {},
): string {
  const serverAddress = credential.server_addr.trim();
  if (!serverAddress || /[\r\n]/.test(serverAddress)) {
    throw new Error(
      "Server address is required for Docker agent configuration.",
    );
  }
  const lines = [
    "version: v1",
    "options:",
    "  mode: node",
    "  agent-type: docker",
    `  server-address: ${serverAddress}`,
    "  ca-cert: /etc/rlark/certs/ca.crt",
    "  client-cert: /etc/rlark/certs/node.crt",
    "  client-key: /etc/rlark/certs/node.key",
    "  node-state-dir: /var/lib/rlark/agent",
    "  metrics-bind-address: :8081",
  ];
  if (options.enableDockerProbe) {
    lines.push("  docker-endpoint: unix:///var/run/docker.sock");
  }
  return `${lines.join("\n")}\n`;
}

export function buildDockerNodeCompose(
  options: DockerNodeDeploymentOptions = {},
): string {
  const image = resolveImage(options);
  const probeMount = options.enableDockerProbe
    ? "      - /var/run/docker.sock:/var/run/docker.sock:ro\n"
    : "";
  return `services:
  rlark-agent-node:
    image: ${image}
    restart: unless-stopped
    command:
      - /usr/local/bin/agent
      - --config
      - /etc/rlark/agent/agent.yaml
    volumes:
      - ./agent.yaml:/etc/rlark/agent/agent.yaml:ro
      - ./certs/ca.crt:/etc/rlark/certs/ca.crt:ro
      - ./certs/node.crt:/etc/rlark/certs/node.crt:ro
      - ./certs/node.key:/etc/rlark/certs/node.key:ro
      - ./state:/var/lib/rlark/agent
${probeMount}    ports:
      - "127.0.0.1:8081:8081"
    healthcheck:
      test: ["CMD", "/usr/local/bin/agent", "healthcheck", "--url", "http://127.0.0.1:8081/readyz"]
      interval: 10s
      timeout: 3s
      retries: 3
      start_period: 10s
`;
}

export function buildDockerNodeSetupCommands(zh: boolean): string {
  const note = zh
    ? "# 先将 compose.yaml、agent.yaml 与 certs/ 下三个文件写入该目录"
    : "# First write compose.yaml, agent.yaml and the three certs/* files into this directory";
  return `umask 077
install -d -m 0700 ${DOCKER_NODE_DEPLOYMENT_DIR}
install -d -m 0755 ${DOCKER_NODE_DEPLOYMENT_DIR}/certs
install -d -m 0700 ${DOCKER_NODE_DEPLOYMENT_DIR}/state
${note}
chmod 0600 ${DOCKER_NODE_DEPLOYMENT_DIR}/certs/node.key
chmod 0644 ${DOCKER_NODE_DEPLOYMENT_DIR}/certs/ca.crt ${DOCKER_NODE_DEPLOYMENT_DIR}/certs/node.crt
cd ${DOCKER_NODE_DEPLOYMENT_DIR}
docker compose up -d
docker compose ps
docker compose logs -f rlark-agent-node`;
}
