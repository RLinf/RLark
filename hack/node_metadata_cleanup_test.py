"""Validate the bilingual operator cleanup example without contacting a cluster."""

import copy
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]


class CleanupExampleTest(unittest.TestCase):
    def test_conditional_patch_and_failure_paths(self):
        scripts = []
        for language in ("", "zh/"):
            text = (ROOT / f"apps/rlark/docs/{language}admin-guide/nodes.md").read_text()
            scripts.append(text.split("<<'PY'\n", 1)[1].split("\nPY\n", 1)[0])
        self.assertEqual(scripts[0], scripts[1])
        with tempfile.TemporaryDirectory() as directory:
            script = Path(directory) / "cleanup.py"
            snapshot = Path(directory) / "node.json"
            script.write_text(scripts[0])
            for field in ("labels", "annotations"):
                key = f"rlark.io/node-{field}-owner"
                record = {"version": 1, "namespace": "scope", "nodeUID": "old",
                          "backendUID": "native", field: {"example.com/a~b": "v", "absent": "v"}}
                raw = json.dumps(record)
                node = {"metadata": {"uid": "native", "resourceVersion": "7",
                                     "annotations": {key: raw}, "labels": {}}}
                node["metadata"][field]["example.com/a~b"] = "v"
                node["metadata"][field]["foreign"] = "keep"

                def run(value):
                    snapshot.write_text(json.dumps(value))
                    return subprocess.run([sys.executable, "-O", str(script), str(snapshot),
                                           key, "scope", "old"], capture_output=True, text=True)

                result = run(node)
                self.assertEqual(result.returncode, 0, result.stderr)
                patch = json.loads(result.stdout)
                self.assertEqual(patch[0], {"op": "test", "path": "/metadata/uid", "value": "native"})
                self.assertEqual(patch[1]["path"], "/metadata/resourceVersion")
                removals = [p["path"] for p in patch if p["op"] == "remove"]
                self.assertEqual(removals, [f"/metadata/{field}/example.com~1a~0b",
                                           "/metadata/annotations/" + key.replace("/", "~1")])
                for property_name in ("version", "namespace", "nodeUID", "backendUID", field):
                    invalid = copy.deepcopy(node)
                    bad_record = copy.deepcopy(record)
                    bad_record[property_name] = None
                    invalid["metadata"]["annotations"][key] = json.dumps(bad_record)
                    self.assertNotEqual(run(invalid).returncode, 0)
                drifted = copy.deepcopy(node)
                drifted["metadata"][field]["example.com/a~b"] = "foreign-change"
                self.assertNotEqual(run(drifted).returncode, 0)
                invalid = copy.deepcopy(node)
                bad_record = copy.deepcopy(record)
                bad_record[field] = {"rlark.io/tenant-id": "default"}
                invalid["metadata"]["annotations"][key] = json.dumps(bad_record)
                self.assertNotEqual(run(invalid).returncode, 0)


if __name__ == "__main__":
    unittest.main()
