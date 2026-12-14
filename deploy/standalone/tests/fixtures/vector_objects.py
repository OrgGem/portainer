"""Minimal PUT receiver in the disposable collector namespace. No real AWS access."""
import gzip
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
from pathlib import Path
import urllib.parse


class Sink(BaseHTTPRequestHandler):
    def do_POST(self):
        if urllib.parse.urlsplit(self.path).path != "/_bulk":
            return self.send_error(404)
        payload = self.rfile.read(int(self.headers["Content-Length"]))
        if self.headers.get("Content-Encoding") == "gzip":
            payload = gzip.decompress(payload)
        with open("/tmp/bulk", "ab") as output:
            output.write(payload)
        body = b'{"took":1,"errors":false,"items":[{"index":{"status":201}}]}'
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_PUT(self):
        path = urllib.parse.unquote(urllib.parse.urlsplit(self.path).path)
        payload = self.rfile.read(int(self.headers["Content-Length"]))
        rows = [json.loads(line) for line in gzip.decompress(payload).splitlines()]
        code = 503 if Path("/tmp/block").exists() else 200
        with open("/tmp/events", "a", encoding="utf-8") as events:
            print(json.dumps([code, path, rows]), file=events)
        self.send_response(code)
        self.send_header("Content-Length", "0")
        self.end_headers()


Path("/tmp/block").touch()
HTTPServer(("127.0.0.1", 9100), Sink).serve_forever()
