#!/usr/bin/env python3
"""Write synthetic OCI image layouts for scripts/ocm-test.sh.

Usage: mkimages.py <output-dir> <service>...
  Writes <output-dir>/<service>.oci.tar for each service. Each tar is a
  valid OCI layout. Most hold one manifest, one config blob and one layer blob.
  inventory-connector is a multi-arch image index, and telemetry-store writes
  "./"-prefixed tar entries. Prints a JSON object that maps each service to the
  digest that index.json lists and to one layer digest.

The images contain no real software. They only give the bundle scripts and
OCM something with the same structure as `skopeo copy ... oci-archive:`.
"""
import hashlib
import io
import json
import os
import sys
import tarfile


def sha(data):
    return hashlib.sha256(data).hexdigest()


# Fixture variety. The real images differ the same way.
MULTI_ARCH = {"inventory-connector"}  # the layout index.json points to an image index
DOT_PREFIX = {"telemetry-store"}      # tar entries carry a "./" prefix, as some tools write them

MANIFEST_TYPE = "application/vnd.oci.image.manifest.v1+json"
INDEX_TYPE = "application/vnd.oci.image.index.v1+json"


def image(svc, arch):
    """Return (config, layer, manifest) blobs for one platform."""
    layer = f"layer-{svc}-{arch}".encode() if arch else f"layer-{svc}".encode()
    config = json.dumps({"architecture": arch or "amd64", "os": "linux",
                         "rootfs": {"type": "layers", "diff_ids": ["sha256:" + sha(layer)]}}).encode()
    manifest = json.dumps({
        "schemaVersion": 2,
        "mediaType": MANIFEST_TYPE,
        "config": {"mediaType": "application/vnd.oci.image.config.v1+json",
                   "digest": "sha256:" + sha(config), "size": len(config)},
        "layers": [{"mediaType": "application/vnd.oci.image.layer.v1.tar",
                    "digest": "sha256:" + sha(layer), "size": len(layer)}],
    }).encode()
    return config, layer, manifest


def main():
    out, services = sys.argv[1], sys.argv[2:]
    os.makedirs(out, exist_ok=True)
    digests = {}
    for svc in services:
        blobs = []
        if svc in MULTI_ARCH:
            platforms = []
            for arch in ("amd64", "arm64"):
                config, layer, manifest = image(svc, arch)
                blobs += [config, layer, manifest]
                platforms.append({"mediaType": MANIFEST_TYPE, "digest": "sha256:" + sha(manifest),
                                  "size": len(manifest), "platform": {"architecture": arch, "os": "linux"}})
            top = json.dumps({"schemaVersion": 2, "mediaType": INDEX_TYPE, "manifests": platforms}).encode()
            top_type = INDEX_TYPE
            blobs.append(top)
            layer = blobs[1]
        else:
            config, layer, top = image(svc, None)
            top_type = MANIFEST_TYPE
            blobs += [config, layer, top]
        index = json.dumps({"schemaVersion": 2, "manifests": [{
            "mediaType": top_type, "digest": "sha256:" + sha(top), "size": len(top)}]}).encode()
        prefix = "./" if svc in DOT_PREFIX else ""
        entries = [(prefix + "oci-layout", b'{"imageLayoutVersion":"1.0.0"}'), (prefix + "index.json", index)]
        entries += [(f"{prefix}blobs/sha256/{sha(blob)}", blob) for blob in blobs]
        with tarfile.open(f"{out}/{svc}.oci.tar", "w") as archive:
            for name, data in entries:
                info = tarfile.TarInfo(name)
                info.size = len(data)
                archive.addfile(info, io.BytesIO(data))
        digests[svc] = {"manifest": "sha256:" + sha(top), "layer": "sha256:" + sha(layer)}
    print(json.dumps(digests))


if __name__ == "__main__":
    main()
