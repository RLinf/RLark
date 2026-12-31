import assert from "node:assert/strict";
import test from "node:test";
import {
  validClusterID,
  nodeServiceRequest,
  resolveClusterClientID,
} from "../dist/test/utils/enrollment.js";
import { certificatesApi, clustersApi } from "../dist/test/backend.js";
import {
  ApiError,
  creationFailureOutcome,
  signingFailureOutcome,
} from "../dist/test/api.js";

const cluster = {
  id: "rlark-lab",
  clientId: "lab",
  agentNamespace: "rlark-lab",
  name: "rlark-lab",
  uid: "uid-1",
  tenantId: "tenant-a",
  managementMode: "NodeOnly",
};

test("enrollment validates IDs without substituting hostname, namespace or category", () => {
  for (const id of ["", "UPPER", "-lab", "lab-", "a".repeat(58), "a.b"])
    assert.equal(validClusterID(id), false);
  for (const id of ["lab", "lab-01", "a".repeat(57)])
    assert.equal(validClusterID(id), true);
  assert.deepEqual(nodeServiceRequest(cluster, "stable-node", "Raw"), {
    cluster_id: "lab",
    cluster_uid: "uid-1",
    tenant_id: "tenant-a",
    node_id: "stable-node",
    runtime: "Raw",
  });
  for (const change of [
    { uid: undefined },
    { tenantId: undefined },
    { managementMode: undefined },
    { managementMode: "ClusterAgent" },
    { agentNamespaceConflict: true },
    { clientId: "other" },
    { agentNamespace: "clusters" },
  ]) {
    assert.throws(() =>
      nodeServiceRequest({ ...cluster, ...change }, "node", "Docker"),
    );
  }
  for (const nodeID of ["", " node", "node ", "x".repeat(254)])
    assert.throws(() => nodeServiceRequest(cluster, nodeID, "Docker"));
});

test("logical cluster identity uses explicit clientId or controlled canonical namespace fallback only", () => {
  assert.equal(resolveClusterClientID(cluster), "lab");
  assert.equal(
    resolveClusterClientID({
      ...cluster,
      clientId: undefined,
    }),
    "lab",
  );
  assert.equal(
    resolveClusterClientID({
      ...cluster,
      clientId: "wrong",
    }),
    undefined,
  );
  assert.equal(
    resolveClusterClientID({
      ...cluster,
      clientId: undefined,
      agentNamespace: "rlark-rlark-lab",
      id: "rlark-rlark-lab",
    }),
    "rlark-lab",
  );
  assert.equal(
    resolveClusterClientID({
      ...cluster,
      clientId: undefined,
      agentNamespace: "agents",
    }),
    undefined,
  );
  assert.equal(
    resolveClusterClientID({
      ...cluster,
      clientId: undefined,
      agentNamespace: "rlark-Invalid",
    }),
    undefined,
  );
  assert.equal(
    resolveClusterClientID({
      ...cluster,
      agentNamespaceConflict: true,
    }),
    undefined,
  );
});

test("signing and creation failures distinguish rejection, conflict and uncertain delivery", () => {
  const apiError = (status, body) =>
    new ApiError(status, body.message ?? "error", body);
  assert.equal(
    signingFailureOutcome(
      apiError(400, { message: "bad", details: { signingResult: "Rejected" } }),
    ),
    "rejected",
  );
  for (const status of [409, 502, 503]) {
    assert.equal(
      signingFailureOutcome(
        apiError(status, {
          message: "unconfirmed",
          details: { signingResult: "Unconfirmed" },
        }),
      ),
      "unconfirmed",
    );
  }
  assert.equal(
    signingFailureOutcome(apiError(400, { message: "precheck failed" })),
    "failed",
  );
  assert.equal(
    signingFailureOutcome(apiError(409, { message: "conflict" })),
    "failed",
  );
  assert.equal(
    signingFailureOutcome(apiError(503, { message: "upstream" })),
    "unconfirmed",
  );
  assert.equal(signingFailureOutcome(new TypeError("failed to fetch")), "unconfirmed");

  assert.equal(
    creationFailureOutcome(apiError(409, { message: "exists" })),
    "conflict",
  );
  assert.equal(
    creationFailureOutcome(apiError(400, { message: "invalid" })),
    "rejected",
  );
  assert.equal(
    creationFailureOutcome(apiError(503, { message: "timeout" })),
    "unconfirmed",
  );
  assert.equal(
    creationFailureOutcome(new TypeError("failed to fetch")),
    "unconfirmed",
  );
});

test("provisioning preserves explicit identity and does not retry unknown signing results", async () => {
  globalThis.sessionStorage = { getItem: () => "test-token" };
  let calls = [];
  globalThis.fetch = async (path, init) => {
    calls.push({ path, body: JSON.parse(init.body) });
    assert.equal(init.method, "POST");
    if (path.endsWith("clusters/node-service"))
      return Response.json(
        { data: { ...cluster, tenantId: "default" } },
        { status: 201 },
      );
    throw new Error("connection lost");
  };
  const created = await clustersApi.createNodeService("lab");
  assert.equal(created.uid, "uid-1");
  assert.deepEqual(calls[0], {
    path: "/api/v1/clusters/node-service",
    body: { cluster_id: "lab", tenant_id: "default" },
  });
  await assert.rejects(
    certificatesApi.signNodeService(
      nodeServiceRequest(cluster, "stable-node", "Docker"),
    ),
    /connection lost/,
  );
  assert.equal(calls.length, 2);
  assert.equal(calls[1].body.cluster_id, "lab");
  assert.equal(calls[1].body.cluster_uid, "uid-1");
  assert.equal(calls[1].body.tenant_id, "tenant-a");
  for (const status of [403, 409, 502]) {
    let attempts = 0;
    globalThis.fetch = async () => {
      attempts++;
      return Response.json({ message: "rejected" }, { status });
    };
    await assert.rejects(
      certificatesApi.signNodeService(
        nodeServiceRequest(cluster, "stable-node", "Raw"),
      ),
      (e) => e instanceof ApiError && e.status === status,
    );
    assert.equal(attempts, 1);
  }
  globalThis.fetch = async () => Response.json({ data: {} }, { status: 201 });
  await assert.rejects(clustersApi.createNodeService("lab"), /unconfirmed/);
  globalThis.fetch = async () => Response.json({ node_key: "not-a-complete-delivery" });
  await assert.rejects(certificatesApi.signNodeService(nodeServiceRequest(cluster, "stable-node", "Raw")), /unconfirmed/);
});
