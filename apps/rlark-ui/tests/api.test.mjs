import assert from "node:assert/strict";
import test from "node:test";
import { redact } from "../dist/test/logger.js";

import {
  AUTH_ROLE_KEY,
  AUTH_TENANT_KEY,
  AUTH_TOKEN_KEY,
  ApiError,
  clearAuthSession,
  errorMessage,
  hasAuthSession,
  storeAuthSession,
  UNAUTHORIZED_EVENT,
  request,
} from "../dist/test/api.js";
import {
  apiReferenceApi,
  clustersApi,
  clusterAccessApi,
  domainsApi,
  nodesApi,
  systemConfigApi,
  sshKeysApi,
  terminalApi,
  jobsApi,
  certificatesApi,
} from "../dist/test/backend.js";

test("Worker terminal binds the socket to the tab session without putting credentials in the URL", (t) => {
  const previous = {
    sessionStorage: globalThis.sessionStorage,
    location: globalThis.location,
    WebSocket: globalThis.WebSocket,
  };
  t.after(() => Object.assign(globalThis, previous));
  globalThis.sessionStorage = storage();
  globalThis.location = { protocol: "https:", host: "rlark.test" };
  globalThis.WebSocket = class {
    constructor(url, protocols) {
      this.url = url;
      this.protocols = protocols;
    }
  };
  const worker =
    "wss://rlark.test/api/v1/rlinf.io/v1alpha1/pods/worker/terminal";
  assert.equal(terminalApi.createSocket("worker"), null);
  sessionStorage.setItem(AUTH_TOKEN_KEY, "invalid protocol");
  assert.equal(terminalApi.createSocket("worker"), null);
  sessionStorage.setItem(AUTH_TOKEN_KEY, "tab.one.jwt");
  const socket = terminalApi.createSocket("worker");
  assert.equal(socket.url, worker + "?auth=tab");
  assert.deepEqual(socket.protocols, [
    "rlark.terminal.v1",
    "rlark.bearer.tab.one.jwt",
  ]);
  assert.deepEqual(redact({ "Sec-WebSocket-Protocol": socket.protocols }), {
    "Sec-WebSocket-Protocol": "[REDACTED]",
  });
  sessionStorage.setItem(AUTH_TENANT_KEY, "te-aaaaaaaaaaaaaaaa");
  sessionStorage.setItem(AUTH_TOKEN_KEY, "tab.two.jwt");
  const next = terminalApi.createSocket("worker");
  assert.equal(next.url, worker + "?tenant=te-aaaaaaaaaaaaaaaa&auth=tab");
  assert.deepEqual(next.protocols, [
    "rlark.terminal.v1",
    "rlark.bearer.tab.two.jwt",
  ]);
});

function storage() {
  const values = new Map();
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

test("cluster access test and mode changes fence the saved revision and omit credentials", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const calls = [];
  globalThis.fetch = async (input, init) => {
    calls.push([String(input), init.method, JSON.parse(init.body)]);
    return Response.json({ success: true });
  };
  const p = { clusterID: "a", clusterUID: "uid", profileID: "id", revision: 2 };
  const expected = {
    expectedClusterUID: "uid",
    expectedProfileID: "id",
    expectedRevision: 2,
  };
  await clusterAccessApi.apply(p, "test");
  await clusterAccessApi.apply(p, "direct");
  assert.deepEqual(calls, [
    ["/api/v1/clusters/a/access/test", "POST", expected],
    ["/api/v1/clusters/a/access/mode", "PUT", { ...expected, mode: "direct" }],
  ]);
});

test("both cluster modes create empty resources without calling signing", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const calls = [];
  globalThis.fetch = async (input, init) => {
    calls.push(String(input));
    assert.equal(String(input), "/api/v1/clusters");
    assert.equal(init.method, "POST");
    const body = JSON.parse(init.body);
    assert.equal(body.tenant_id, "default");
    assert.equal(body.cluster_id, "lab");
    return new Response(
      JSON.stringify({
        data: {
          id: "lab",
          uid: "scope-uid",
          managementMode: body.management_mode,
        },
      }),
    );
  };
  for (const mode of ["ClusterAgent", "NodeOnly"])
    assert.equal((await clustersApi.create("lab", mode)).managementMode, mode);
  assert.deepEqual(calls, ["/api/v1/clusters", "/api/v1/clusters"]);
  globalThis.fetch = async () =>
    new Response(JSON.stringify({ data: { id: "lab" } }));
  await assert.rejects(
    clustersApi.create("lab", "ClusterAgent"),
    /unconfirmed/,
  );
});

test("credential list reads can be cancelled without issuing credentials", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const controller = new AbortController();
  let calls = 0;
  globalThis.fetch = async (input, init) => {
    calls++;
    assert.equal(String(input), "/api/v1/certificates/agent");
    assert.equal(init.method ?? "GET", "GET");
    assert.equal(init.signal, controller.signal);
    return new Response(
      JSON.stringify([
        { cluster_id: "lab", server_addr: "https://server.example" },
      ]),
    );
  };
  assert.equal(
    (await certificatesApi.list(controller.signal))[0].cluster_id,
    "lab",
  );
  assert.equal(calls, 1);
});

test("access history follows cursors, isolates instances and revokes by fingerprint", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const scope = { cluster_id: "lab", cluster_uid: "uid", tenant_id: "default" };
  const id = "a".repeat(64);
  const signal = new AbortController().signal;
  globalThis.fetch = async (input, init) => {
    const url = new URL(input, "https://example.test");
    assert.equal(url.searchParams.get("cluster_uid"), "uid");
    if (init.method === "POST") {
      assert.equal(url.pathname, `/api/v1/certificates/access/${id}/revoke`);
      return new Response('{"ok":true}');
    }
    assert.equal(init.signal, signal);
    const second = url.searchParams.get("continue") === "next";
    return new Response(
      JSON.stringify({
        items: second
          ? [{ ...scope, id, issued_at: "2026-01-01" }]
          : [
              {
                cluster_id: "lab",
                legacy: true,
                profile: "agent",
                issued_at: "0001-01-01",
              },
            ],
        continue: second ? "" : "next",
        can_revoke: true,
      }),
    );
  };
  const result = await certificatesApi.access(scope, signal);
  assert.equal(result.items.length, 1);
  assert.equal(result.cursor, "next");
  const next = await certificatesApi.access(scope, signal, result.cursor);
  assert.equal(next.items[0].id, id);
  assert.equal(next.cursor, "");
  await certificatesApi.revokeAccess(scope, id);
  globalThis.fetch = async () =>
    new Response(
      JSON.stringify({ items: [{ ...scope, cluster_uid: "other" }] }),
    );
  await assert.rejects(certificatesApi.access(scope, signal), /scope mismatch/);
});

test("personal key operations use stable IDs and the selected tenant", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const calls = [];
  globalThis.fetch = async (input, init) => {
    calls.push([init.method || "GET", String(input)]);
    assert.equal(init.headers.get("X-RLark-Tenant"), "te-a");
    return new Response("[]", { headers: { "X-RLark-Tenant": "te-a" } });
  };
  await sshKeysApi.rename("sk-42", "Laptop", "te-a");
  await sshKeysApi.remove("sk-42", "te-a");
  await sshKeysApi.directory(undefined, "te-a");
  assert.deepEqual(calls, [
    ["PATCH", "/api/v1/ssh-user-keys/sk-42"],
    ["DELETE", "/api/v1/ssh-user-keys/sk-42"],
    ["GET", "/api/v1/ssh-user-keys"],
  ]);
});

test("Job edit binds the PUT to the form's source and omits lifecycle metadata", async (t) => {
  globalThis.sessionStorage = storage();
  const source = { name: "saved", uid: "archived-uid", resourceVersion: "9" };
  const spec = { suspended: false, domain: "edited" };
  const labels = { env: "dev" };
  const annotations = { note: "edited", "rlark.io/restarted-at": "now" };
  const fetch = t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.equal(
      String(url),
      "/api/v1/rlinf.io/v1alpha1/jobs/saved?mergeMetadata=true",
    );
    assert.equal(init.method, "PUT");
    assert.deepEqual(JSON.parse(init.body), {
      metadata: { ...source, labels, annotations },
      spec,
    });
    return Response.json({ metadata: { name: "saved", uid: "new" } });
  });
  const body = {
    metadata: {
      uid: "different",
      resourceVersion: "10",
      deletionTimestamp: "2026-12-23T10:00:00Z",
      finalizers: ["old"],
      ownerReferences: [{ uid: "old-owner" }],
      labels,
      annotations,
    },
    spec,
  };
  assert.equal((await jobsApi.replaceEdited(source, body)).metadata.uid, "new");
  for (const key of ["uid", "resourceVersion"]) {
    await assert.rejects(
      jobsApi.replaceEdited({ ...source, [key]: "" }, body),
      /Refresh/,
    );
  }
  assert.equal(fetch.mock.callCount(), 1);
});

test("refreshing a failed Job edit only reads an identity; retry uses the explicitly chosen version", async (t) => {
  globalThis.sessionStorage = storage();
  const source = Object.freeze({
    name: "saved",
    uid: "old",
    resourceVersion: "9",
  });
  const restored = { ...source, uid: "restored", resourceVersion: "10" };
  const changed = { ...restored, resourceVersion: "11" };
  const draft = { spec: { domain: "edited", tasks: [{ name: "from-form" }] } };
  const calls = [];
  let observed = source;
  t.mock.method(globalThis, "fetch", async (url, init) => {
    const method = init.method ?? "GET";
    calls.push(method);
    if (method === "GET") {
      assert.equal(String(url), "/api/v1/rlinf.io/v1alpha1/jobs/saved");
      return Response.json({
        metadata: observed,
        spec: { domain: "not-the-draft" },
      });
    }
    const body = JSON.parse(init.body);
    assert.deepEqual(body.spec, draft.spec);
    if (
      body.metadata.uid === source.uid ||
      body.metadata.resourceVersion !== changed.resourceVersion
    )
      return Response.json({ message: "conflict" }, { status: 409 });
    assert.deepEqual(body.metadata, changed);
    return Response.json(body);
  });
  await assert.rejects(jobsApi.replaceEdited(source, draft), /conflict/);
  assert.deepEqual(calls, ["PUT"]);
  assert.equal(await jobsApi.refreshEditTarget(source), null); // snapshot has not caught up
  observed = restored;
  const candidate = await jobsApi.refreshEditTarget(source);
  assert.deepEqual(candidate, restored);
  assert.deepEqual(calls, ["PUT", "GET", "GET"]);
  observed = changed;
  await assert.rejects(jobsApi.replaceEdited(candidate, draft), /conflict/);
  const latest = await jobsApi.refreshEditTarget(candidate);
  assert.deepEqual(latest, changed);
  assert.deepEqual(
    (await jobsApi.replaceEdited(latest, draft)).spec,
    draft.spec,
  );
  assert.deepEqual(calls, ["PUT", "GET", "GET", "PUT", "GET", "PUT"]);
});

test("Job edit refresh rejects unavailable, mismatched, deleting or incomplete targets without writing", async (t) => {
  globalThis.sessionStorage = storage();
  const source = { name: "saved", uid: "old", resourceVersion: "9" };
  let response;
  t.mock.method(globalThis, "fetch", async (_url, init) => {
    assert.equal(init.method ?? "GET", "GET");
    return response;
  });
  for (const metadata of [
    undefined,
    { ...source, name: "other" },
    { ...source, uid: "" },
    { ...source, resourceVersion: "" },
    { ...source, deletionTimestamp: "now", uid: "new" },
  ]) {
    response = Response.json({ metadata });
    await assert.rejects(jobsApi.refreshEditTarget(source));
  }
  response = Response.json({ message: "not visible" }, { status: 404 });
  await assert.rejects(jobsApi.refreshEditTarget(source), /not visible/);
});

test("SSH key directories verify the Gateway tenant and bind mutations to that directory", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const alpha = [{ id: "sk-1", user: "training", public_key: "alpha" }];
  const beta = [{ id: "sk-2", user: "training", public_key: "beta" }];
  globalThis.fetch = async (url, init) => {
    assert.equal(String(url), "/api/v1/ssh-user-keys");
    const tenant = init.headers.get("X-RLark-Tenant") || "te-a";
    if (init.method === "POST") {
      assert.equal(tenant, "te-b");
      assert.deepEqual(JSON.parse(init.body), {
        name: "new",
        public_key: "key",
      });
      return new Response(null, { status: 201 });
    }
    return new Response(JSON.stringify(tenant === "te-a" ? alpha : beta), {
      headers: { "X-RLark-Tenant": tenant },
    });
  };
  assert.deepEqual(await sshKeysApi.directory(), {
    tenantID: "te-a",
    keys: alpha,
  });
  assert.deepEqual(await sshKeysApi.directory(undefined, "te-b"), {
    tenantID: "te-b",
    keys: beta,
  });
  await sshKeysApi.create("new", "key", "te-b");
  for (const headers of [{}, { "X-RLark-Tenant": "te-a" }]) {
    globalThis.fetch = async () =>
      new Response(JSON.stringify(alpha), { headers });
    await assert.rejects(sshKeysApi.directory(undefined, "te-b"), /tenant/);
  }
});

test("Job create and edit keep the scope of the selected SSH key directory", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const methods = [];
  globalThis.fetch = async (_url, init) => {
    assert.equal(init.headers.get("X-RLark-Tenant"), "te-a");
    methods.push(init.method);
    return new Response("{}");
  };
  const headers = { "X-RLark-Tenant": "te-a" };
  await jobsApi.create({}, headers);
  await jobsApi.replace("job", {}, undefined, headers);
  await jobsApi.replaceEdited({name:"job",uid:"id",resourceVersion:"1"}, {}, headers);
  assert.deepEqual(methods, ["POST", "PUT", "PUT"]);
});

test("Job start returns the synchronous result without polling or automatic retries", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  let calls = 0;
  let fail = true;
  globalThis.fetch = async (input, init) => {
    calls++;
    assert.equal(String(input), "/api/v1/rlinf.io/v1alpha1/jobs/job/start");
    assert.equal(init.method, "POST");
    assert.equal(init.headers.get("Idempotency-Key"), null);
    if (fail) {
      fail = false;
      throw new Error("transport lost");
    }
    return new Response(JSON.stringify({ metadata: { name: "job" } }), {
      status: 200,
    });
  };
  await assert.rejects(jobsApi.setStopped("job", false), /transport lost/);
  assert.equal(calls, 1);
  const response = await jobsApi.setStopped("job", false);
  assert.equal(response.status, 200);
  assert.deepEqual(await response.json(), { metadata: { name: "job" } });
  assert.equal(calls, 2);
});

test("request attaches the JWT and preserves headers", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  storeAuthSession("jwt-token", "admin");
  globalThis.fetch = async (_input, init) => {
    assert.equal(init.headers.get("Authorization"), "Bearer jwt-token");
    assert.equal(init.headers.get("Content-Type"), "application/json");
    assert.equal(init.headers.get("Accept-Language"), "zh");
    return new Response(null, { status: 200 });
  };

  const response = await request("/api/v1/clusters", {
    headers: { "Content-Type": "application/json" },
  });
  assert.equal(response.status, 200);
  assert.equal(hasAuthSession("admin"), true);
});

test("request clears the session after a 401", async () => {
  globalThis.sessionStorage = storage();
  let eventType = "";
  globalThis.window = { dispatchEvent: (event) => (eventType = event.type) };
  sessionStorage.setItem(AUTH_TOKEN_KEY, "expired");
  sessionStorage.setItem(AUTH_ROLE_KEY, "user");
  globalThis.fetch = async () => new Response(null, { status: 401 });

  await assert.rejects(() => request("/api/v1/clusters"));
  assert.equal(sessionStorage.getItem(AUTH_TOKEN_KEY), null);
  assert.equal(eventType, UNAUTHORIZED_EVENT);
  clearAuthSession();
});

test("request reports the detail of canonical and legacy error bodies", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const bodies = [
    { code: "RESOURCE_ALREADY_EXISTS", message: "public key already exists" },
    { error: "public key already exists" },
  ];
  globalThis.fetch = async () =>
    new Response(JSON.stringify(bodies.shift()), {
      status: 409,
      headers: { "Content-Type": "application/json" },
    });

  for (let attempt = 0; attempt < 2; attempt += 1) {
    const error = await request("/api/v1/ssh-user-keys", {
      method: "POST",
      body: {},
    }).then(
      () => null,
      (reason) => reason,
    );
    assert.ok(error instanceof ApiError);
    assert.equal(error.status, 409);
    assert.equal(error.message, "public key already exists");
    assert.equal(errorMessage(error.body), "public key already exists");
  }
});

test("request falls back to the raw body when it carries no detail", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  globalThis.fetch = async () =>
    new Response("upstream failure", { status: 502 });

  const error = await request("/api/v1/clusters").then(
    () => null,
    (reason) => reason,
  );
  assert.equal(error.message, "upstream failure");
  assert.equal(errorMessage(error.body), "");
});

test("cluster lifecycle actions use the gateway lifecycle route", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const calls = [];
  globalThis.fetch = async (input, init) => {
    calls.push({ input: String(input), init });
    return new Response(JSON.stringify({ data: {} }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  };

  await clustersApi.lifecycle("cluster/a", "delete");

  assert.equal(calls[0].input, "/api/v1/clusters/cluster%2Fa/delete");
  assert.equal(calls[0].init.method, "POST");
});

test("resource APIs encode paths, query values, and JSON bodies", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const calls = [];
  globalThis.fetch = async (input, init) => {
    calls.push({ input: String(input), init });
    return new Response(JSON.stringify({ items: [] }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  };

  await nodesApi.list({ labelSelector: "rlark.io/cluster-id=a/b" });
  await domainsApi.create({ metadata: { name: "domain-a" } });

  assert.equal(
    calls[0].input,
    "/api/v1/rlinf.io/v1alpha1/nodes?labelSelector=rlark.io%2Fcluster-id%3Da%2Fb",
  );
  assert.equal(calls[1].init.method, "POST");
  assert.equal(calls[1].init.headers.get("Content-Type"), "application/json");
  assert.equal(calls[1].init.body, '{"metadata":{"name":"domain-a"}}');
});

test("system config API shares reads and refreshes its cache after update", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  let calls = 0;
  globalThis.fetch = async (_input, init) => {
    calls += 1;
    const config =
      init?.method === "PUT"
        ? { ssh: { jumpHost: "new.example.com", jumpPort: "22" } }
        : { ssh: { jumpHost: "old.example.com", jumpPort: "22" } };
    return new Response(JSON.stringify(config), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  };

  const [first, second] = await Promise.all([
    systemConfigApi.get({ refresh: true }),
    systemConfigApi.get(),
  ]);
  assert.equal(calls, 1);
  assert.equal(first.ssh.jumpHost, "old.example.com");
  assert.equal(second.ssh.jumpHost, "old.example.com");

  await systemConfigApi.update({ ssh: { jumpHost: "new.example.com" } });
  const cached = await systemConfigApi.get();
  assert.equal(calls, 2);
  assert.equal(cached.ssh.jumpHost, "new.example.com");
});

test("API reference is loaded from Gateway", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  globalThis.fetch = async (input) => {
    assert.equal(String(input), "/api/v1/api-reference");
    return new Response(
      JSON.stringify({
        title: { zh: "接口参考", en: "API Reference" },
        description: { zh: "接口", en: "APIs" },
        sections: [],
      }),
      { status: 200, headers: { "Content-Type": "application/json" } },
    );
  };

  const reference = await apiReferenceApi.get();
  assert.equal(reference.title.en, "API Reference");
});
