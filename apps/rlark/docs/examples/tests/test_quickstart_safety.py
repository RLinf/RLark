"""Run the Quick Start preflight and allocation steps with disposable fixtures."""

import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

EXAMPLES = Path(__file__).resolve().parents[1]


class QuickstartRuntimeTest(unittest.TestCase):
    def prepare(self, path):
        return subprocess.run([sys.executable, EXAMPLES / "quickstart-runtime.py", path],
                              capture_output=True, text=True)

    def test_unmarked_directory_and_symlink_are_never_cleaned(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            data = root / "admin.kubeconfig"
            data.write_text("user data")
            self.assertNotEqual(self.prepare(root).returncode, 0)
            link = root / "linked"
            link.symlink_to(root, target_is_directory=True)
            self.assertNotEqual(self.prepare(link).returncode, 0)
            self.assertEqual(data.read_text(), "user data")
            self.assertFalse((root / ".rlark-quickstart").exists())

    def test_rerun_preserves_other_files_and_rejects_redirected_output(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp) / "user's scratch"
            self.assertEqual(self.prepare(root).returncode, 0)
            (root / "keep").write_text("user data")
            self.assertEqual(self.prepare(root).returncode, 0)
            (root / "admin.kubeconfig").symlink_to(root / "keep")
            self.assertNotEqual(self.prepare(root).returncode, 0)
            self.assertEqual((root / "keep").read_text(), "user data")

    def test_both_entrypoints_check_before_cleanup(self):
        for name in ("quickstart.sh", "quickstart-cp.sh"):
            script = (EXAMPLES / name).read_text()
            self.assertNotIn("rm -rf", script)
            self.assertLess(script.index("docker info"), script.index("quickstart-runtime.py"))
            self.assertLess(script.index("quickstart-runtime.py"), script.index("down -v"))
            self.assertIn('GOSUMDB="${GOSUMDB:-sum.golang.org}"', script)


@unittest.skipUnless(shutil.which("jq"), "jq is required")
class QuickstartGrantTest(unittest.TestCase):
    def exercise(self, failure=""):
        script = (EXAMPLES / "quickstart.sh").read_text()
        start = script.index("ensure_default_grant()")
        end = script.index("# Step 11:", start)
        self.assertLess(end, script.index('apply -f "$SCRIPT_DIR/cross-cluster-ping.yaml"'))
        with tempfile.TemporaryDirectory() as temp:
            fixture = r'''
set -euo pipefail
RUNTIME_DIR=.
CLUSTER_COUNT=1
log() { :; }
warn() { :; }
ok() { :; }
err() { echo "$1" >&2; exit 1; }
sleep() { :; }
kubectl() { echo '{"items":[{"metadata":{"name":"node","uid":"uid-1"}}]}'; }
gateway_curl() {
  if [[ "$1" == */nodes ]]; then
    cat nodes
  elif [[ "$1" == "-X" ]]; then
    [[ "$2" == POST && "$3" == */tenants/default/usage-bindings ]]
    cat >> requests
    if [[ "$failure" != conflict ]]; then
      jq '{items:[. + {tenantId:"default"}]}' requests > bindings
    fi
    [[ "$failure" == "" ]]
  else
    [[ "$1" == */tenants/default/usage-bindings ]]
    cat bindings
  fi
}
'''
            root = Path(temp)
            cid = "rlark-agent-my-cluster-1"
            node = {"metadata": {"name": "node", "namespace": cid},
                    "status": {"kubernetesNodeUID": "stale" if failure == "uid" else "uid-1",
                               "observedNodeLabels": {"rlark.io/cluster-id": cid}}}
            (root / "nodes").write_text(json.dumps({"items": [node] * (2 if failure == "duplicate" else 1)}))
            (root / "bindings").write_text('{"items":[]}')
            result = subprocess.run(["bash", "-c", fixture + script[start:end] + '\nensure_default_grant node\n'],
                                    cwd=temp, env={**os.environ, "failure": failure},
                                    capture_output=True, text=True)
            requests = root / "requests"
            return result, json.loads(requests.read_text()) if requests.exists() else None

    def test_grant_verified_and_reused_after_success_or_lost_response(self):
        for mode in ("", "lost"):
            result, req = self.exercise(mode)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(req, {"resourceName": "node", "resourceKind": "Node",
                                   "bindingType": "exclusive", "allowedOperations": ["use", "schedule"]})

    def test_unconfirmed_grant_blocks_submission(self):
        result, _ = self.exercise("conflict")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("No exclusive", result.stderr)

    def test_stale_or_ambiguous_node_never_granted(self):
        for mode in ("uid", "duplicate"):
            result, req = self.exercise(mode)
            self.assertNotEqual(result.returncode, 0)
            self.assertIsNone(req)
