"""Validate current orphan-cleanup evidence and emit conditional DeleteOptions."""
import json
import sys


def delete_options(clusters, node, tasks, backend):
    metadata = node["metadata"]
    namespace, name = metadata["namespace"], metadata["name"]
    candidates = [c for c in clusters["items"] if c.get("spec", {}).get("agentNamespace") == namespace]
    if len(candidates) != 1:
        raise ValueError("ambiguous or absent Cluster scope")
    cluster = candidates[0]
    cm, cs = cluster["metadata"], cluster.get("spec", {})
    if cm.get("deletionTimestamp") or cs.get("delisted") or cs.get("managementMode", "ClusterAgent") not in ("", "ClusterAgent"):
        raise ValueError("Cluster lifecycle or mode conflict")
    tenant = lambda m: m.get("labels", {}).get("rlark.io/tenant-id") or "default"
    if tenant(metadata) != tenant(cm):
        raise ValueError("tenant conflict")
    spec = node.get("spec", {})
    if spec.get("identity", {}).get("id") or spec.get("runtime", {}).get("type", spec.get("agentType", "Kubernetes")) not in ("", "Kubernetes"):
        raise ValueError("not a Kubernetes discovery Node")
    for owner in metadata.get("ownerReferences", []):
        if owner.get("kind") == "Cluster" and (owner.get("apiVersion") != "rlinf.io/v1alpha1" or owner.get("name") != cm["name"] or owner.get("uid") != cm.get("uid")):
            raise ValueError("foreign Cluster instance owner")
    scopes = [c for c in backend.get("clusters", []) if c.get("namespace") == namespace]
    if len(scopes) != 1 or scopes[0].get("error") or scopes[0].get("cluster") != cm["name"]:
        raise ValueError("backend scope not verified")
    uid = node.get("status", {}).get("kubernetesNodeUID")
    if not uid or metadata.get("deletionTimestamp"):
        raise ValueError("missing backend observation or deleting Node")
    native = [n for n in scopes[0].get("nodes", []) if n.get("name") == name]
    if len(native) > 1 or (native and (native[0].get("managed") or native[0].get("uid") != uid)):
        raise ValueError("backend managed, replaced or unknown identity")
    if any(name in t.get("status", {}).get("observedNodes", []) for t in tasks["items"]):
        raise ValueError("Task still observes Node")
    if not metadata.get("uid") or not metadata.get("resourceVersion"):
        raise ValueError("missing management preconditions")
    return {"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": {
        "uid": metadata["uid"], "resourceVersion": metadata["resourceVersion"]}}


if __name__ == "__main__":
    try:
        print(json.dumps(delete_options(*(json.load(open(path)) for path in sys.argv[1:]))))
    except (ValueError, KeyError, TypeError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
