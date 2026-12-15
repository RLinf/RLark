import assert from "node:assert/strict";
import test from "node:test";

import {
  AUTH_ROLE_KEY,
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
  domainsApi,
  nodesApi,
  systemConfigApi,
  sshKeysApi,
  jobsApi,
} from "../dist/test/backend.js";

function storage() {
  const values = new Map();
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

test("SSH key deletion supports stable IDs and legacy indices", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const paths = [];
  globalThis.fetch = async (input, init) => {
    paths.push(String(input));
    assert.equal(init.method, "DELETE");
    return new Response(null, { status: 200 });
  };
  await sshKeysApi.remove("alice", "sk-42");
  await sshKeysApi.remove("alice", 0);
  assert.deepEqual(paths, ["/api/v1/ssh-user-keys/sk-42?user=alice", "/api/v1/ssh-user-keys/0?user=alice"]);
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
    if (fail) { fail = false; throw new Error("transport lost"); }
    return new Response(JSON.stringify({ metadata: { name: "job" } }), { status: 200 });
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
