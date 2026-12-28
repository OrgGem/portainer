"""Exercise the real Vector templates against isolated HTTP sink doubles.

TEST_VECTOR_BINARY=/path/to/vector python3 test_receivers.py
"""

import contextlib
import gzip
import http.client
import http.server
import json
import os
from pathlib import Path
import queue
import socket
import ssl
import subprocess
import tempfile
import threading
import time
import unittest

HERE = Path(__file__).resolve().parent
VECTOR = os.environ.get("TEST_VECTOR_BINARY")


def free_address():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()


def certificates(root):
    def openssl(*args):
        subprocess.run(
            ["openssl", *args],
            check=True,
            cwd=root,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
        )

    openssl(
        "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1",
        "-nodes", "-days", "1", "-subj", "/CN=Fixture", "-keyout", "ca.key",
        "-out", "clients.pem",
    )
    for role in ("server", "client"):
        openssl(
            "req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1",
            "-nodes", "-subj", f"/CN={role}", "-keyout", f"{role}.key",
            "-out", f"{role}.csr",
        )
        (root / "ext").write_text(
            "subjectAltName=IP:127.0.0.1\n" + f"extendedKeyUsage={role}Auth\n"
        )
        openssl(
            "x509", "-req", "-in", f"{role}.csr", "-days", "1", "-CA", "clients.pem",
            "-CAkey", "ca.key", "-CAcreateserial", "-out", f"{role}.pem",
            "-extfile", "ext",
        )


class Sink(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_HEAD(self):
        self.send_response(200)
        self.end_headers()

    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'{"status":"green"}')

    def do_PUT(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        if body[:2] == b"\x1f\x8b":
            body = gzip.decompress(body)
        self.server.received.put((self.path, self.headers, body))
        self.send_response(200)
        self.end_headers()
        if self.path.startswith("/_bulk"):
            self.wfile.write(b'{"errors":false,"items":[]}')

    do_POST = do_PUT


@contextlib.contextmanager
def receiver(kind, root):
    sink = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Sink)
    sink.received = queue.Queue()
    threading.Thread(target=sink.serve_forever, daemon=True).start()
    addr = free_address()
    endpoint = f"http://127.0.0.1:{sink.server_port}"
    source = (
        (HERE / "receiver.yaml").read_text()
        .replace("/etc/audit", str(root))
        .replace("0.0.0.0:8688", f"{addr[0]}:{addr[1]}")
        .replace("/var/lib/vector", str(root))
    )
    config = (
        (HERE / f"{kind}.yaml").read_text()
        .replace("/etc/audit", str(root))
        .replace("https://elasticsearch:9200", endpoint)
        .replace("https://loki:3100", endpoint)
        .replace("type: aws_s3", f"type: aws_s3\n    endpoint: {endpoint}\n    force_path_style: true")
    )
    (root / "source.yaml").write_text(source)
    (root / "sink.yaml").write_text(config)
    (root / "elastic.json").write_text('{"key":"test-fixture"}')
    (root / "loki.json").write_text('{"token":"test-fixture"}')
    env = {
        "AWS_ACCESS_KEY_ID": "fixture",
        "AWS_SECRET_ACCESS_KEY": "fixture",
        "AWS_EC2_METADATA_DISABLED": "true",
        "VECTOR_LOG": "info",
    }
    with (root / "vector.log").open("w") as log:
        proc = subprocess.Popen(
            [VECTOR, "--config", "source.yaml", "--config", "sink.yaml", "--threads", "1"],
            env=env, stdout=log, stderr=log, cwd=root,
        )
        try:
            for _ in range(1200):
                if proc.poll() is not None:
                    raise RuntimeError("Vector did not start")
                with socket.socket() as s:
                    if s.connect_ex(addr) == 0:
                        break
                time.sleep(0.05)
            else:
                raise TimeoutError("Vector failed to bind")
            yield addr, sink.received
        except Exception:
            print((root / "vector.log").read_text()[-4096:])
            raise
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=3)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
            sink.shutdown()
            sink.server_close()


@unittest.skipUnless(VECTOR, "set TEST_VECTOR_BINARY to Vector 0.63")
class AuditVectorTest(unittest.TestCase):
    def test_sink_templates(self):
        for kind in ("elasticsearch", "loki", "s3"):
            with self.subTest(kind=kind), tempfile.TemporaryDirectory() as temp:
                root = Path(temp)
                certificates(root)
                with receiver(kind, root) as (addr, received):
                    tls = ssl.create_default_context(cafile=str(root / "clients.pem"))
                    tls.load_cert_chain(str(root / "client.pem"), str(root / "client.key"))
                    data = b"".join(
                        json.dumps({
                            "id": f"audit-fixture-{idx}",
                            "category": "audit",
                            "action": "vector.test",
                            "result": "succeeded",
                            "timestamp": int(time.time()),
                            "schemaVersion": 1,
                        }).encode() + b"\n" for idx in range(2)
                    )
                    with contextlib.closing(http.client.HTTPSConnection(*addr, context=tls, timeout=12)) as conn:
                        conn.request("POST", "/audit", data, {"Content-Type": "application/x-ndjson"})
                        self.assertEqual(conn.getresponse().status, 200)
                    path, headers, body = received.get(timeout=12)
                    if kind == "elasticsearch":
                        self.assertTrue(path.startswith("/_bulk"))
                        self.assertEqual(headers["Authorization"], "ApiKey test-fixture")
                        self.assertIn(b'"_id":"audit-fixture-0"', body)
                        self.assertIn(b'"_id":"audit-fixture-1"', body)
                    elif kind == "loki":
                        self.assertTrue(path.startswith("/loki/api/v1/push"))
                        self.assertEqual(headers["Authorization"], "Bearer test-fixture")
                        self.assertTrue(body)
                    else:
                        self.assertTrue(path.startswith("/example-audit-bucket/portainer-audit/"))
                        self.assertIn(".jsonl.gz", path)
                        self.assertEqual(
                            [json.loads(line)["id"] for line in body.splitlines()],
                            ["audit-fixture-0", "audit-fixture-1"],
                        )


if __name__ == "__main__":
    unittest.main()
