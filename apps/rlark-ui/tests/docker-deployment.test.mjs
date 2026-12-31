import assert from "node:assert/strict";
import test from "node:test";
import {
  buildDockerNodeAgentConfig,
  buildDockerNodeCompose,
  buildDockerNodeSetupCommands,
  DEFAULT_DOCKER_AGENT_IMAGE,
} from "../dist/test/utils/dockerDeployment.js";

const credential = {
  server_addr: "https://rlark-server.example:8443",
  ca_cert: "CA-SECRET-MARKER",
  node_cert: "CERT-SECRET-MARKER",
  node_key: "PRIVATE-KEY-SECRET-MARKER",
};

test("Docker node sample generates a Compose-managed Agent config without embedding secrets", () => {
  const agent = buildDockerNodeAgentConfig(credential);
  const compose = buildDockerNodeCompose();
  for (const text of [agent, compose]) {
    assert.doesNotMatch(text, /CA-SECRET-MARKER|CERT-SECRET-MARKER|PRIVATE-KEY-SECRET-MARKER/);
  }
  assert.match(agent, /^version: v1$/m);
  assert.match(agent, /^\s+mode: node$/m);
  assert.match(agent, /^\s+agent-type: docker$/m);
  assert.match(agent, /^\s+server-address: https:\/\/rlark-server\.example:8443$/m);
  assert.match(agent, /^\s+node-state-dir: \/var\/lib\/rlark\/agent$/m);
  assert.doesNotMatch(agent, /docker-endpoint/);
  assert.match(compose, /rlark-agent-node:/);
  assert.match(compose, new RegExp(`image: ${DEFAULT_DOCKER_AGENT_IMAGE.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`));
  assert.match(compose, /restart: unless-stopped/);
  assert.match(compose, /\/usr\/local\/bin\/agent/);
  assert.match(compose, /healthcheck:/);
  assert.match(
    compose,
    /healthcheck.*--url.*http:\/\/127\.0\.0\.1:8081\/readyz/,
  );
  assert.match(compose, /node\.key:\/etc\/rlark\/certs\/node\.key:ro/);
  assert.match(compose, /\.\/state:\/var\/lib\/rlark\/agent/);
  assert.doesNotMatch(compose, /docker\.sock/);
  assert.doesNotMatch(compose, /systemd|systemctl/);
});

test("Docker deployment options control image and optional read-only probe mount", () => {
  const agent = buildDockerNodeAgentConfig(credential, {
    enableDockerProbe: true,
  });
  const compose = buildDockerNodeCompose({
    image: "registry.example/rlark:v1.2.3",
    enableDockerProbe: true,
  });
  assert.match(agent, /^\s+docker-endpoint: unix:\/\/\/var\/run\/docker\.sock$/m);
  assert.match(compose, /image: registry\.example\/rlark:v1\.2\.3/);
  assert.match(
    compose,
    /\/var\/run\/docker\.sock:\/var\/run\/docker\.sock:ro/,
  );
});

test("Docker setup commands use Compose and enforce certificate and state permissions", () => {
  const commands = buildDockerNodeSetupCommands(false);
  assert.match(commands, /umask 077/);
  assert.match(commands, /install -d -m 0700 \/opt\/rlark\/agent-node\/state/);
  assert.match(commands, /chmod 0600 \/opt\/rlark\/agent-node\/certs\/node\.key/);
  assert.match(commands, /docker compose up -d/);
  assert.match(commands, /docker compose ps/);
  assert.match(commands, /docker compose logs -f rlark-agent-node/);
  assert.doesNotMatch(commands, /systemd|systemctl/);
});
