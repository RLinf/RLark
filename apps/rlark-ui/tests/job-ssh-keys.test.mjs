import assert from "node:assert/strict";
import test from "node:test";
import {
  workerSSHAccess,
  workerSSHCommand,
  initialJobSSHKeys,
  findSSHKeyDuplicate,
  sshKeyConflictMessage,
  sshKeyCreateConflict,
  groupSSHUserKeys,
  partitionSelectableSSHPublicKeys,
  resolveSSHKeyOwners,
  splitSSHPublicKeys,
} from "../dist/test/utils/sshKeys.js";
import { generateJobCRD, jobForClone } from "../dist/test/utils/job.js";

const aliceKey = "ssh-ed25519 AAAA-alice";
const bobKey = "ssh-rsa AAAA-bob";

test("cloning your own Job preselects exactly its registered keys after a rename", () => {
  const source = Object.freeze({
    creatorID: "u-alice",
    owner: "previous-name",
    sshPublicKey: [aliceKey, bobKey, "removed"].join("\n"),
  });
  const draft = jobForClone(source, "u-alice");
  const directory = [aliceKey, bobKey, "another"].map((public_key) => ({
    public_key,
  }));
  assert.deepEqual(
    partitionSelectableSSHPublicKeys(
      splitSSHPublicKeys(draft.sshPublicKey),
      directory,
    ),
    { known: [aliceKey, bobKey], orphaned: ["removed"] },
  );
});

test("a copy starts without any keys when creator identity differs or is unknown", () => {
  for (const [creatorID, subject] of [
    ["u-alice", "u-bob"],
    ["u-alice", undefined],
    [undefined, "u-bob"],
    [undefined, undefined],
    ["", ""],
  ]) {
    const source = Object.freeze({
      creatorID,
      owner: "u-bob",
      command: "echo ready",
      sshPublicKey: [aliceKey, bobKey].join("\n"),
    });
    const draft = jobForClone(source, subject);
    assert.deepEqual(draft, { ...source, sshPublicKey: "" });
    assert.deepEqual(splitSSHPublicKeys(draft.sshPublicKey), []);
    draft.sshPublicKey = bobKey;
    assert.equal(source.sshPublicKey, [aliceKey, bobKey].join("\n"));
  }
});

test("splits all injected SSH public keys from a Job", () => {
  assert.deepEqual(splitSSHPublicKeys(` ${aliceKey}\r\n\n${bobKey} `), [
    aliceKey,
    bobKey,
  ]);
});

test("rejects duplicate SSH key names and contents", () => {
  const knownKeys = [
    { index: 0, user: "alice", public_key: aliceKey, added_at: "" },
  ];

  assert.equal(findSSHKeyDuplicate(" alice ", bobKey, knownKeys), "name");
  assert.equal(
    findSSHKeyDuplicate("bob", ` ${aliceKey} `, knownKeys),
    "publicKey",
  );
  assert.equal(findSSHKeyDuplicate("bob", bobKey, knownKeys), null);
});

test("deleting a personal key releases its name and material for registration", () => {
  const device = { id: "sk-1", name: "Laptop", public_key: aliceKey };
  const before = [device];
  assert.equal(findSSHKeyDuplicate("Laptop", aliceKey, before), "publicKey");
  assert.equal(findSSHKeyDuplicate("Laptop", "", before), "name");
  const after = before.filter((key) => key.id !== device.id);
  assert.equal(findSSHKeyDuplicate("Laptop", aliceKey, after), null);
});

test("registration conflicts never need another member's inventory", () => {
  const conflict = sshKeyCreateConflict("ssh_public_key_registered");
  assert.equal(conflict, "publicKey");
  assert.match(sshKeyConflictMessage(conflict, true), /已在当前租户登记/);
  assert.match(
    sshKeyConflictMessage(conflict, false),
    /registered in this tenant/,
  );
  assert.equal(sshKeyCreateConflict(""), "unknown");
  assert.doesNotMatch(sshKeyConflictMessage("rename", true), /内容/);
});

test("enabling SSH on copies selects only still personal keys for the original creator", () => {
  const source = Object.freeze({
    creatorID: "alice",
    sshPublicKey: [aliceKey + " old", bobKey, "removed"].join("\n"),
  });
  const personal = [
    { public_key: aliceKey + " current" },
    { public_key: "ssh-rsa another" },
  ];
  assert.deepEqual(
    initialJobSSHKeys(personal, jobForClone(source, "alice").sshPublicKey),
    [aliceKey + " current"],
  );
  assert.deepEqual(
    initialJobSSHKeys(
      [{ public_key: bobKey }],
      jobForClone(source, "bob").sshPublicKey,
    ),
    [],
  );
  assert.deepEqual(initialJobSSHKeys(personal, ""), []);
  assert.deepEqual(initialJobSSHKeys([], source.sshPublicKey), []);
  assert.deepEqual(
    initialJobSSHKeys(personal),
    personal.map((k) => k.public_key),
  );
  assert.deepEqual(
    partitionSelectableSSHPublicKeys([aliceKey], personal.slice(1)).known,
    [],
  );
});

test("groups duplicate public key records into one selectable option", () => {
  assert.deepEqual(
    groupSSHUserKeys([
      { index: 0, user: "alice", public_key: aliceKey, added_at: "" },
      { index: 0, user: "bob", public_key: bobKey, added_at: "" },
      { index: 1, user: "carol", public_key: aliceKey, added_at: "" },
      { index: 2, user: "empty", public_key: "  ", added_at: "" },
    ]),
    [
      {
        publicKey: aliceKey,
        owners: [
          { user: "alice", index: 0 },
          { user: "carol", index: 1 },
        ],
      },
      { publicKey: bobKey, owners: [{ user: "bob", index: 0 }] },
    ],
  );
});

test("resolves every owner for each injected key", () => {
  assert.deepEqual(
    resolveSSHKeyOwners(`${aliceKey}\n${bobKey}`, [
      { index: 1, user: "alice", public_key: aliceKey, added_at: "" },
      { index: 0, user: "bob", public_key: bobKey, added_at: "" },
    ]),
    [
      { publicKey: aliceKey, owners: [{ user: "alice", index: 1 }] },
      { publicKey: bobKey, owners: [{ user: "bob", index: 0 }] },
    ],
  );
});

test("keeps injected keys visible after their registered owner is removed", () => {
  assert.deepEqual(resolveSSHKeyOwners(aliceKey, []), [
    { publicKey: aliceKey, owners: [] },
  ]);
});

test("drops cloned public keys whose owner record was deleted", () => {
  const knownKeys = [
    { index: 0, user: "bob", public_key: bobKey, added_at: "" },
  ];

  assert.deepEqual(
    partitionSelectableSSHPublicKeys([aliceKey, bobKey], knownKeys),
    { known: [bobKey], orphaned: [aliceKey] },
  );
});

test("keeps every cloned public key that is still registered", () => {
  const knownKeys = [
    { index: 0, user: "alice", public_key: aliceKey, added_at: "" },
    { index: 0, user: "bob", public_key: bobKey, added_at: "" },
  ];

  assert.deepEqual(
    partitionSelectableSSHPublicKeys([aliceKey, bobKey], knownKeys),
    { known: [aliceKey, bobKey], orphaned: [] },
  );
});

test("drops every cloned public key when the registry is empty", () => {
  assert.deepEqual(partitionSelectableSSHPublicKeys([aliceKey], []), {
    known: [],
    orphaned: [aliceKey],
  });
});

test("preserves every selected SSH public key in the submitted Job", () => {
  const sshPublicKey = `${aliceKey}\n${bobKey}`;
  const roleResources = {
    actor: {
      role: "actor",
      cluster: "cluster-a",
      nodeSelector: "",
      replicas: 1,
      cpu: "1",
      memory: "1Gi",
      gpu: "0",
      devices: [],
      image: "busybox:latest",
      prepareScript: "",
      envs: [],
      mounts: [],
    },
  };

  const job = generateJobCRD({
    name: "jo-ssh-keys",
    type: "Custom",
    headerRole: "actor",
    roles: ["actor"],
    roleResources,
    runScript: "echo ready",
    domain: "",
    sshPublicKey,
  });

  assert.equal(job.spec.sshPublicKey, sshPublicKey);
});

test("bastion command encodes the account and tenant independently of key names", () => {
  const expected = `ssh -o 'ProxyCommand=ssh -l "account:u-user@default" -p 2222 -W %h:%p -- jump.example' -p 22 -- root@pod-a`;
  assert.equal(
    workerSSHCommand("jump.example", "2222", "default", "pod-a", "u-user", 22),
    expected,
  );
  assert.match(
    workerSSHCommand("[::1]", "", "te-a", "pod-a", "u-a"),
    /account:u-a@te-a.*-- ::1/,
  );
  assert.match(
    workerSSHCommand("jump", "", "", ""),
    /account:.*RLARK_SSH_SUBJECT.*RLARK_TENANT_ID/,
  );
  for (const args of [
    ["invalid host", "22", "te-a", "pod"],
    ["host", "99999", "te-a", "pod"],
    ["host", "", "te-a", "-bad"],
    ["host", "", "bad tenant", "pod"],
    ["host", "", "te-a", "pod", "bad'alias"],
    ["host", "", "te-a", "pod", "u-user", 2200],
  ])
    assert.equal(workerSSHCommand(...args), "");
});

test("each authorized personal key produces the same login for the Worker", () => {
  const directory = [
    { name: "aorui", ownerId: "u-user", public_key: aliceKey + " registered" },
    { name: "ywb", ownerId: "u-user", public_key: bobKey },
  ];
  const task = (keys) => ({
    spec: {
      environments: [
        {
          type: "rlinf.io/ssh",
          version: "v1",
          parameters: { authorizedKeys: keys, port: 22 },
        },
      ],
    },
  });
  for (const keys of [
    [aliceKey + " workload"],
    [bobKey],
    [aliceKey + "\n" + bobKey],
  ]) {
    assert.deepEqual(workerSSHAccess(task(keys), directory), {
      ownerId: "u-user",
      port: 22,
    });
  }
  assert.equal(
    workerSSHAccess(task(["ssh-ed25519 OTHER"]), directory).ownerId,
    undefined,
  );
  assert.equal(
    workerSSHAccess(task([aliceKey]), [
      { user: "u-user", public_key: aliceKey },
    ]).ownerId,
    undefined,
  );
  assert.equal(workerSSHAccess(undefined, directory), undefined);
});
