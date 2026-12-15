"""Pure evidence checks; no live APIs or deletion calls."""
import copy
import unittest

from node_cleanup_check import delete_options


class CleanupCheckTest(unittest.TestCase):
    def fixture(self):
        cluster = {"metadata": {"name": "cluster", "uid": "cluster"}, "spec": {"agentNamespace": "scope"}}
        node = {"metadata": {"name": "node", "namespace": "scope", "uid": "management", "resourceVersion": "10"},
                "status": {"kubernetesNodeUID": "native"}}
        return {"items": [cluster]}, node, {"items": []}, {"clusters": [{"namespace": "scope", "cluster": "cluster", "nodes": []}]}

    def test_empty_reachable_cluster_and_preconditions(self):
        result = delete_options(*self.fixture())
        self.assertEqual(result["preconditions"], {"uid": "management", "resourceVersion": "10"})

    def test_fail_closed_and_recovery(self):
        for case in ("duplicate", "tenant", "owner", "replaced", "error", "observed", "no_uid", "managed"):
            with self.subTest(case=case):
                clusters, node, tasks, backend = self.fixture()
                if case == "duplicate":
                    clusters["items"].append(copy.deepcopy(clusters["items"][0]))
                elif case == "tenant":
                    node["metadata"]["labels"] = {"rlark.io/tenant-id": "foreign"}
                elif case == "owner":
                    node["metadata"]["ownerReferences"] = [{"kind": "Cluster", "uid": "foreign"}]
                elif case in ("replaced", "managed"):
                    backend["clusters"][0]["nodes"] = [{"name": "node", "uid": "other" if case == "replaced" else "native", "managed": case == "managed"}]
                elif case == "error":
                    backend["clusters"][0]["error"] = "unavailable"
                elif case == "observed":
                    tasks["items"] = [{"status": {"observedNodes": ["node"]}}]
                else:
                    node["status"] = {}
                with self.assertRaises(ValueError):
                    delete_options(clusters, node, tasks, backend)
                self.assertIn("preconditions", delete_options(*self.fixture()))


if __name__ == "__main__":
    unittest.main()
