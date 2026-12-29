#!/usr/bin/env python3
"""Minimal in-memory OCI registry for scripts/ocm-test.sh.

Test double only. It speaks enough of the OCI distribution API for
`ocm transfer`, `ocm get`, `ocm verify` and `ocm download`: monolithic and
chunked blob uploads, manifests by tag and digest, and deletion of blobs and manifests. It has no
authentication and no persistence. It listens on 127.0.0.1 only.

Usage: registry.py <port-file>
  Binds a free port and writes the port number to <port-file>.

Blob deletion (DELETE /v2/<name>/blobs/<digest>) removes the blob for every
repository. Manifest deletion (DELETE /v2/<name>/manifests/<tag or digest>)
removes one reference in one repository. DELETE /v2/<name> removes every
manifest of one repository. The test uses them to simulate a partial push and
a manual cleanup.
"""
import hashlib
import re
import sys
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

blobs, manifests, uploads = {}, {}, {}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def _send(self, code, body=b"", headers=None):
        self.send_response(code)
        for key, value in (headers or {}).items():
            self.send_header(key, value)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def _body(self):
        length = int(self.headers.get("Content-Length") or 0)
        return self.rfile.read(length) if length else b""

    def _route(self):
        path = self.path.split("?")[0]
        query = {}
        if "?" in self.path:
            query = dict(item.split("=", 1) for item in self.path.split("?", 1)[1].split("&"))
        return path, query

    def do_GET(self):
        self._get()

    def do_HEAD(self):
        self._get()

    def _get(self):
        path, _ = self._route()
        if path in ("/v2/", "/v2"):
            return self._send(200, b"{}")
        match = re.match(r"^/v2/(.+)/blobs/(sha256:[0-9a-f]+)$", path)
        if match:
            blob = blobs.get(match.group(2))
            if blob is None:
                return self._send(404, b'{"errors":[{"code":"BLOB_UNKNOWN"}]}')
            return self._send(200, blob, {"Docker-Content-Digest": match.group(2),
                                          "Content-Type": "application/octet-stream"})
        match = re.match(r"^/v2/(.+)/manifests/(.+)$", path)
        if match:
            entry = manifests.get((match.group(1), match.group(2)))
            if entry is None:
                return self._send(404, b'{"errors":[{"code":"MANIFEST_UNKNOWN"}]}')
            content_type, body = entry
            return self._send(200, body, {"Content-Type": content_type,
                                          "Docker-Content-Digest": "sha256:" + hashlib.sha256(body).hexdigest()})
        self._send(404, b"{}")

    def do_POST(self):
        path, query = self._route()
        match = re.match(r"^/v2/(.+)/blobs/uploads/$", path)
        if not match:
            return self._send(404)
        body = self._body()
        if "digest" in query:
            digest = query["digest"].replace("%3A", ":")
            blobs[digest] = body
            return self._send(201, b"", {"Location": f"/v2/{match.group(1)}/blobs/{digest}",
                                         "Docker-Content-Digest": digest})
        upload = uuid.uuid4().hex
        uploads[upload] = body
        self._send(202, b"", {"Location": f"/v2/{match.group(1)}/blobs/uploads/{upload}",
                              "Docker-Upload-UUID": upload, "Range": "0-0"})

    def do_PATCH(self):
        path, _ = self._route()
        match = re.match(r"^/v2/(.+)/blobs/uploads/([0-9a-f]+)$", path)
        if not match:
            return self._send(404)
        uploads[match.group(2)] += self._body()
        self._send(202, b"", {"Location": path, "Docker-Upload-UUID": match.group(2),
                              "Range": f"0-{len(uploads[match.group(2)]) - 1}"})

    def do_PUT(self):
        path, query = self._route()
        match = re.match(r"^/v2/(.+)/blobs/uploads/([0-9a-f]+)$", path)
        if match:
            data = uploads.pop(match.group(2), b"") + self._body()
            digest = query["digest"].replace("%3A", ":")
            blobs[digest] = data
            return self._send(201, b"", {"Location": f"/v2/{match.group(1)}/blobs/{digest}",
                                         "Docker-Content-Digest": digest})
        match = re.match(r"^/v2/(.+)/manifests/(.+)$", path)
        if match:
            body = self._body()
            digest = "sha256:" + hashlib.sha256(body).hexdigest()
            content_type = self.headers.get("Content-Type", "application/vnd.oci.image.manifest.v1+json")
            manifests[(match.group(1), match.group(2))] = (content_type, body)
            manifests[(match.group(1), digest)] = (content_type, body)
            return self._send(201, b"", {"Docker-Content-Digest": digest, "Location": path})
        self._send(404)

    def do_DELETE(self):
        path, _ = self._route()
        match = re.match(r"^/v2/(.+)/manifests/(.+)$", path)
        if match and manifests.pop((match.group(1), match.group(2)), None) is not None:
            return self._send(202)
        # Not part of the distribution API: delete a whole repository, like
        # deleting a package in GHCR. Blobs are global here and stay.
        match = re.match(r"^/v2/([^/].*)$", path)
        if match and "/manifests/" not in path and "/blobs/" not in path:
            gone = [key for key in manifests if key[0] == match.group(1)]
            for key in gone:
                del manifests[key]
            return self._send(202 if gone else 404)
        match = re.match(r"^/v2/(.+)/blobs/(sha256:[0-9a-f]+)$", path)
        if match and blobs.pop(match.group(2), None) is not None:
            return self._send(202)
        self._send(404)


class Server(ThreadingHTTPServer):
    def handle_error(self, request, client_address):
        # Clients close connections early. That is not an error in a test double.
        if not isinstance(sys.exc_info()[1], (ConnectionResetError, BrokenPipeError)):
            super().handle_error(request, client_address)


def main():
    server = Server(("127.0.0.1", 0), Handler)
    with open(sys.argv[1], "w", encoding="utf-8") as port_file:
        port_file.write(str(server.server_address[1]))
    server.serve_forever()


if __name__ == "__main__":
    main()
