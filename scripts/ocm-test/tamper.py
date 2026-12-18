#!/usr/bin/env python3
"""Rewrite the unsigned part of a component descriptor in the test registry.

Usage: tamper.py <registry host:port> <repository> <tag>

The signature covers the digest of each resource but not access.localReference,
which says where OCM fetches the content from. This script points the
localReference of the first image at the digest of the second image and stores
the changed descriptor, and the config that names it, under the same tag. The signed digest of the descriptor
stays the same. scripts/ocm-test.sh uses it to test that the publish script
compares the whole descriptor and not only the signed digest.
"""
import hashlib
import json
import sys
import urllib.request


def request(method, url, data=None, content_type=None):
    req = urllib.request.Request(url, data=data, method=method)
    if content_type:
        req.add_header("Content-Type", content_type)
    req.add_header("Accept", "application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json")
    with urllib.request.urlopen(req) as response:
        return response.read()


def digest(data):
    return "sha256:" + hashlib.sha256(data).hexdigest()


def main():
    host, repo, tag = sys.argv[1:4]
    base = f"http://{host}/v2/{repo}"

    index = json.loads(request("GET", f"{base}/manifests/{tag}"))
    entry = next(m for m in index["manifests"]
                 if m.get("artifactType") == "application/vnd.ocm.software.component-descriptor.v2")
    manifest = json.loads(request("GET", f"{base}/manifests/{entry['digest']}"))
    layer = next(l for l in manifest["layers"]
                 if l["mediaType"] == "application/vnd.ocm.software.component-descriptor.v2+json")
    descriptor = json.loads(request("GET", f"{base}/blobs/{layer['digest']}"))

    resources = descriptor["component"]["resources"]
    resources[0]["access"]["localReference"] = "sha256:" + resources[1]["digest"]["value"]
    new_descriptor = json.dumps(descriptor, separators=(",", ":")).encode()

    layer["digest"], layer["size"] = digest(new_descriptor), len(new_descriptor)
    request("POST", f"{base}/blobs/uploads/?digest={layer['digest']}", new_descriptor, "application/octet-stream")

    # The component config names the descriptor layer, and OCM reads that one.
    config = json.loads(request("GET", f"{base}/blobs/{manifest['config']['digest']}"))
    config["componentDescriptorLayer"].update(digest=layer["digest"], size=layer["size"])
    new_config = json.dumps(config, separators=(",", ":")).encode()
    manifest["config"]["digest"], manifest["config"]["size"] = digest(new_config), len(new_config)
    request("POST", f"{base}/blobs/uploads/?digest={manifest['config']['digest']}", new_config, "application/octet-stream")

    new_manifest = json.dumps(manifest, separators=(",", ":")).encode()
    request("PUT", f"{base}/manifests/{digest(new_manifest)}", new_manifest, manifest["mediaType"])

    entry["digest"], entry["size"] = digest(new_manifest), len(new_manifest)
    new_index = json.dumps(index, separators=(",", ":")).encode()
    request("PUT", f"{base}/manifests/{tag}", new_index, index["mediaType"])


if __name__ == "__main__":
    main()
