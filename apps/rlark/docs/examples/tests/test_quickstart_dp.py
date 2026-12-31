"""Exercise the data-plane script without Docker, Kubernetes, or network access.

Run: python3 -m unittest discover -s apps/rlark/docs/examples/tests
"""

import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

import yaml


EXAMPLES = Path(__file__).resolve().parents[1]
STUB = r'''
import base64, json, os, pathlib, sys
name = pathlib.Path(sys.argv[0]).name
args = sys.argv[1:]
with open(os.environ["CALL_LOG"], "a") as log:
    log.write(json.dumps([name, args]) + "\n")
failure = os.environ.get("FAILURE", "")
if name == "kubectl":
    for arg in args:
        if arg.startswith("--from-file=kubeconfig.yaml="):
            assert pathlib.Path(arg.split("=", 2)[2]).is_file(), "control-plane kubeconfig missing"
    if "-" in args:
        # Drain piped manifests so the upstream producer never sees SIGPIPE.
        sys.stdin.read()
    if "secret" in args and "get" in args:
        if failure == "secret":
            sys.exit(1)
        print(json.dumps({"data": {"admin-password": base64.b64encode(b'password"with\\quotes').decode()}}))
    elif "nodes" in args and "get" in args:
        print("test-node")
elif name == "docker" and args[0] == "inspect":
    print("test-network" if args[1] == "kcp" else "172.17.0.2")
elif name == "kind" and args[:2] == ["get", "kubeconfig"]:
    print("test-kubeconfig")
elif name == "curl":
    url = next(a for a in args if a.startswith("http://"))
    if url.endswith("/login"):
        assert json.load(sys.stdin) == {"username": "admin", "password": 'password"with\\quotes'}
        if failure == "login":
            sys.exit(22)
        print(json.dumps({"role": "admin", "token": "test-token"}))
    else:
        assert "Authorization: Bearer test-token" in args, "missing authentication"
        if url.endswith("/certificates/agent"):
            assert json.loads(args[args.index("-d") + 1]) == {"cluster_id": "my-cluster"}
            if failure == "certificate":
                sys.exit(22)
            print(json.dumps({} if failure == "incomplete" else {
                "ca_cert": "ca", "agent_cert": "cert", "agent_key": "key"}))
        else:
            if failure == "nodes":
                sys.exit(22)
            print(json.dumps({"items": [{"metadata": {"name": "test-node", "labels": {
                "rlark.io/cluster-id": "rlark-my-cluster"}}}]}))
'''


@unittest.skipUnless(shutil.which("jq"), "jq is required")
class QuickstartDataPlaneTests(unittest.TestCase):
    def run_script(self, failure="", token=None):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            bin_dir = root / "bin"
            bin_dir.mkdir()
            for name in ("docker", "kind", "kubectl", "curl", "sleep"):
                stub = bin_dir / name
                stub.write_text(f"#!{sys.executable}\n" + STUB)
                stub.chmod(0o755)
            runtime = root / "runtime"
            runtime.mkdir()
            (runtime / "kcp-kubeconfig.yaml").write_text("control-plane-kubeconfig")
            for name in ("agent-rbac.yaml", "agent-deploy.yaml"):
                shutil.copy(EXAMPLES / name, root / name)
            script = root / "quickstart-dp.sh"
            script.write_text((EXAMPLES / script.name).read_text())
            log = root / "calls.jsonl"
            env = dict(os.environ, PATH=f"{bin_dir}:{os.environ['PATH']}",
                       CALL_LOG=str(log), FAILURE=failure,
                       RLARK_RUNTIME_DIR=str(runtime))
            env.pop("RLARK_TOKEN", None)
            if token:
                env["RLARK_TOKEN"] = token
            result = subprocess.run(
                ["bash", str(script), "--cluster-id", "my-cluster"],
                env=env, capture_output=True, text=True, timeout=90,
            )
            calls = [json.loads(line) for line in log.read_text().splitlines()]
            return result, calls

    def test_login_and_all_authenticated_requests(self):
        result, calls = self.run_script()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        urls = [next(a for a in args if a.startswith("http://"))
                for name, args in calls if name == "curl"]
        self.assertEqual(sum(url.endswith("/nodes") for url in urls), 3)
        self.assertTrue(any(url.endswith("/certificates/agent") for url in urls))
        self.assertNotIn("test-token", result.stdout + result.stderr)

    def test_existing_token_skips_password_lookup_and_login(self):
        result, calls = self.run_script(token="test-token")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertFalse(any(name == "kubectl" and "get" in args and "secret" in args
                             for name, args in calls))
        self.assertFalse(any("http://localhost:9000/api/v1/auth/login" in args
                             for _, args in calls))

    def test_authentication_failures_precede_cluster_mutations(self):
        for failure in ("secret", "login", "nodes"):
            with self.subTest(failure=failure):
                result, calls = self.run_script(failure)
                self.assertNotEqual(result.returncode, 0)
                self.assertFalse(any(name in ("kind", "docker") for name, _ in calls))

    def test_incomplete_certificate_response_is_rejected(self):
        result, _ = self.run_script("incomplete")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Incomplete agent certificate response", result.stdout + result.stderr)


class ControlPlaneScriptTests(unittest.TestCase):
    """Guard the control-plane prerequisites that the scripts must satisfy."""

    SCRIPTS = ("quickstart.sh", "quickstart-cp.sh")

    def test_gateway_signing_key_is_provisioned(self):
        # The Gateway exits at startup when jwt-signing-key is shorter than 32 bytes.
        for name in self.SCRIPTS:
            with self.subTest(script=name):
                body = (EXAMPLES / name).read_text()
                self.assertIn("jwt-signing-key=$JWT_SIGNING_KEY", body)
                self.assertIn("secrets.token_hex(32)", body)

    def test_crds_are_established_before_the_control_plane_starts(self):
        # The controller manager indexes custom resources at startup and exits
        # if a CRD is not served yet.
        for name in self.SCRIPTS:
            with self.subTest(script=name):
                body = (EXAMPLES / name).read_text()
                self.assertIn("wait --for=condition=Established", body)
                self.assertLess(body.index("wait --for=condition=Established"),
                                body.index("up -d --force-recreate rlark-server"))

    def test_gateway_readiness_uses_the_login_endpoint(self):
        # An anonymous probe of /api/v1 always returns 401.
        for name in self.SCRIPTS:
            with self.subTest(script=name):
                body = (EXAMPLES / name).read_text()
                self.assertIn("/api/v1/auth/login", body)

    def test_runtime_files_stay_under_home_for_docker_desktop(self):
        # Docker Desktop shares $HOME but not /tmp, so bind-mounted files must
        # live under a configurable directory below $HOME.
        for name in ("quickstart.sh", "quickstart-cp.sh", "quickstart-dp.sh"):
            with self.subTest(script=name):
                body = (EXAMPLES / name).read_text()
                self.assertIn('RUNTIME_DIR="${RLARK_RUNTIME_DIR:-$HOME/.rlark/quickstart}"', body)
                self.assertNotRegex(body, r'"/tmp/|/tmp/[a-z]')

    def test_node_allocation_reader(self):
        services = yaml.safe_load((EXAMPLES / "docker-compose.yml").read_text())["services"]
        gateway = services["rlark-gateway"]
        manager = services["rlark-controller-manager"]
        reader = yaml.safe_load((EXAMPLES / "node-allocation-db.yaml").read_text())
        app = yaml.safe_load((EXAMPLES / "app-db-config.yaml").read_text())
        core = yaml.safe_load((EXAMPLES / "compose-db-config.yaml").read_text())
        self.assertEqual(core["host"], "postgresql")
        for service in (manager, services["rlark-server"]):
            self.assertIn("${DB_CONFIG:-./compose-db-config.yaml}:/etc/rlark/db-config.yaml:ro",
                          service["volumes"])
        for field in ("host", "port", "database", "sslMode"):
            self.assertEqual(reader[field], app[field])
        self.assertNotEqual(reader["user"], app["user"])
        self.assertNotEqual(reader["password"], app["password"])
        self.assertEqual(gateway["environment"]["RLARK_NODE_ALLOCATION_READER"],
                         "${NODE_ALLOCATION_READER-" + reader["user"] + "}")
        path = manager["environment"]["RLARK_NODE_ALLOCATION_DB_CONFIG"]
        self.assertIn("${NODE_ALLOCATION_DB_CONFIG:-./node-allocation-db.yaml}:" + path + ":ro",
                      manager["volumes"])
        self.assertIn("rlark-gateway", manager["depends_on"])
        self.assertFalse(any("node-allocation-db.yaml" in v for name, svc in services.items()
                             if name != "rlark-controller-manager" for v in svc["volumes"]))
        sql = (EXAMPLES / "init-db.sql").read_text()
        self.assertIn(f"CREATE ROLE {reader['user']} LOGIN PASSWORD '{reader['password']}'", sql)
        self.assertIn(f"ALTER ROLE {reader['user']} SET default_transaction_read_only = on", sql)
        self.assertNotIn("GRANT SELECT ON ALL", sql.upper())
        for name in self.SCRIPTS:
            with self.subTest(script=name):
                body = (EXAMPLES / name).read_text()
                self.assertIn('install -m 600 "$SCRIPT_DIR/node-allocation-db.yaml" '
                              '"$RUNTIME_DIR/node-allocation-db.yaml"', body)
                self.assertIn('NODE_ALLOCATION_DB_CONFIG="$RUNTIME_DIR/node-allocation-db.yaml"', body)
                self.assertIn('NODE_ALLOCATION_READER=' + reader["user"], body)

    def test_tenant_network_controller_has_a_separate_writer_and_pool(self):
        services = yaml.safe_load((EXAMPLES / "docker-compose.yml").read_text())["services"]
        manager = services["rlark-controller-manager"]
        gateway = services["rlark-gateway"]["environment"]
        writer = yaml.safe_load((EXAMPLES / "tenant-domain-db.yaml").read_text())
        reader = yaml.safe_load((EXAMPLES / "node-allocation-db.yaml").read_text())
        self.assertNotEqual(reader["user"], writer["user"])
        self.assertEqual(gateway["RLARK_TENANT_DOMAIN_WRITER"], "${TENANT_DOMAIN_WRITER:-" + writer["user"] + "}")
        self.assertIn("RLARK_TENANT_DOMAIN_POOL_CIDR", gateway)
        path = manager["environment"]["RLARK_TENANT_DOMAIN_DB_CONFIG"]
        self.assertIn("${TENANT_DOMAIN_DB_CONFIG:-./tenant-domain-db.yaml}:" + path + ":ro", manager["volumes"])
        sql = (EXAMPLES / "init-db.sql").read_text()
        self.assertIn(f"CREATE ROLE {writer['user']} LOGIN PASSWORD '{writer['password']}'", sql)
        for name in self.SCRIPTS:
            with self.subTest(script=name):
                body = (EXAMPLES / name).read_text()
                self.assertIn('install -m 600 "$SCRIPT_DIR/tenant-domain-db.yaml" "$RUNTIME_DIR/tenant-domain-db.yaml"', body)
                self.assertIn('TENANT_DOMAIN_DB_CONFIG="$RUNTIME_DIR/tenant-domain-db.yaml"', body)

    def test_gateway_enables_the_database_user_system(self):
        # Tenant accounts are assembled from the application database, so the
        # gateway needs its config mounted and the provider flag enabled.
        compose = yaml.safe_load((EXAMPLES / "docker-compose.yml").read_text())
        gateway = next(service for service in compose["services"].values()
                       if any("--application-db-config" in str(part)
                              for part in service.get("command", [])))
        command = [str(part) for part in gateway["command"]]
        self.assertIn("--application-db-config=/etc/rlark/app-db-config.yaml", command)
        self.assertIn("--use-database-user-system", command)
        self.assertTrue(any(":/etc/rlark/app-db-config.yaml" in str(volume)
                            for volume in gateway["volumes"]))
        app_config = yaml.safe_load((EXAMPLES / "app-db-config.yaml").read_text())
        self.assertEqual(app_config["sslMode"], "disable")
        for name in self.SCRIPTS:
            with self.subTest(script=name):
                body = (EXAMPLES / name).read_text()
                self.assertIn("APP_DB_CONFIG=", body)
                self.assertIn("app-db-config.yaml", body)
                self.assertIn('GOPROXY="$GOPROXY" GOSUMDB="$GOSUMDB"', body)


class DataPlaneManifestTests(unittest.TestCase):
    """Guard the data-plane prerequisites for Node registration and placement."""

    SCRIPTS = ("quickstart.sh", "quickstart-dp.sh")

    def test_local_nodes_are_opted_in(self):
        # The Agent skips local Kubernetes Nodes without this label, so no
        # management Node is ever created.
        for name in self.SCRIPTS:
            with self.subTest(script=name):
                body = (EXAMPLES / name).read_text()
                self.assertIn("rlark.io/enabled=true", body)

    def test_cluster_agent_can_read_kubelet_stats(self):
        # Node storage is collected through the API server node proxy, so the
        # Agent ServiceAccount needs the nodes/proxy subresource or every sync
        # fails with 403 and Node status.storage stays empty.
        rules = [rule
                 for doc in yaml.safe_load_all((EXAMPLES / "agent-rbac.yaml").read_text())
                 if doc and doc.get("kind") == "ClusterRole"
                 for rule in doc["rules"]]
        self.assertTrue(any("nodes/proxy" in rule["resources"] and "get" in rule["verbs"]
                            for rule in rules))

    def test_node_agent_daemonset_is_deployed_and_awaited(self):
        # Only --mode=node registers the per-node tunnel that backs the
        # node-heartbeat Lease; without it Nodes stay Offline and Task
        # placement is rejected.
        manifest = (EXAMPLES / "agent-deploy.yaml").read_text()
        self.assertIn("--mode=node", manifest)
        self.assertIn("--mode=cluster", manifest)
        self.assertNotIn("--mode=both", manifest)
        for name in self.SCRIPTS:
            with self.subTest(script=name):
                body = (EXAMPLES / name).read_text()
                self.assertIn("daemonset/rlark-agent-node", body)
                # The DaemonSet selects rlark.io/enabled, so labelling must
                # happen before the rollout wait or it never schedules.
                self.assertLess(body.index("rlark.io/enabled=true"),
                                body.index("daemonset/rlark-agent-node"))


if __name__ == "__main__":
    unittest.main()
