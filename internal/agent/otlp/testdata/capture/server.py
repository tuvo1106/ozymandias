"""Writes the first body posted to /<sdk>/v1/<signal> to /out/<sdk>-<signal>.<pb|json>."""
import gzip
import os
from http.server import BaseHTTPRequestHandler, HTTPServer


class Handler(BaseHTTPRequestHandler):
    def read_chunked(self):
        body = b""
        while size := int(self.rfile.readline().split(b";")[0], 16):
            body += self.rfile.read(size)
            self.rfile.readline()
        self.rfile.readline()
        return body

    def do_POST(self):
        body = self.read_chunked() if "Content-Length" not in self.headers else self.rfile.read(int(self.headers["Content-Length"]))
        if self.headers.get("Content-Encoding") == "gzip":
            body = gzip.decompress(body)
        sdk, _, signal = self.path.strip("/").split("/")
        kind = self.headers["Content-Type"].split(";")[0]
        path = f"/out/{sdk}-{signal}." + ("json" if kind == "application/json" else "pb")
        if not os.path.exists(path):
            with open(path, "wb") as f:
                f.write(body)
        self.send_response(200)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", "2" if kind == "application/json" else "0")
        self.end_headers()
        if kind == "application/json":
            self.wfile.write(b"{}")


HTTPServer(("", 4318), Handler).serve_forever()
