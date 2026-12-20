"""Opt-in TEST_AGENT_ELASTIC=1 for agent_ping_smoke.py.

Use a fresh Linux Docker host without a registered collector. Preload
alpine:3.20, python:3.13-alpine and PORTAINER_TEST_VECTOR_IMAGE. OpenSSL is
required on the runner. TEST_AGENT_DOCKER and TEST_AGENT_SOCKET_VOLUME work
as in log_archive_smoke.py. No credentials, cluster or published port needed.
"""

import base64
import io
import json
import os
from pathlib import Path
import secrets
import subprocess
import tarfile
import tempfile
import time
import urllib.parse
import uuid


# This receiver lives on an internal Docker network. Reject any unauthenticated
# requests and report only the synthetic bulk payloads, never the headers.
RECEIVER = r'''
import gzip
import json
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
import ssl
import time

class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def check(self):
        if self.headers.get("Authorization") == "ApiKey " + Path("/tmp/expected").read_text():
            return True
        print("denied")
        self.send_error(401)
        return False

    def ok(self, payload):
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("X-Elastic-Product", "Elasticsearch")
        self.end_headers()
        self.wfile.write(json.dumps(payload).encode())

    def do_GET(self):
        if self.check():
            assert self.path.split("?")[0] == "/_cluster/health"
            print("health")
            self.ok({"status": "green"})

    def do_POST(self):
        if self.check():
            assert self.path.split("?")[0] == "/_bulk"
            data = self.rfile.read(int(self.headers["Content-Length"]))
            if self.headers.get("Content-Encoding") == "gzip":
                data = gzip.decompress(data)
            lines = [json.loads(line) for line in data.splitlines()]
            assert len(lines) % 2 == 0
            print(json.dumps(lines))
            self.ok({"errors": False, "items": [{"index": {"status": 201}}] * (len(lines) // 2)})

while not Path('/tmp/start').exists():
    time.sleep(0.1)
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain("/tmp/test.pem", "/tmp/test.key")
server = HTTPServer(("0.0.0.0", 9200), Handler)
server.socket = ctx.wrap_socket(server.socket, server_side=True)
print("ready")
server.serve_forever()
'''


def cli(*args, data=None):
    return subprocess.check_output(
        [os.getenv("TEST_AGENT_DOCKER", "docker"), *args], timeout=60, input=data
    ).decode().strip()


def start_receiver(name, network, ca_volume, key):
    cli("run", "-d", "--name", name, "--network", network, "--pull=never",
        "python:3.13-alpine", "python", "-u", "-c", RECEIVER)
    ip = cli("inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name)
    # Only the public certificate is shared with the managed collector.
    with tempfile.TemporaryDirectory() as folder:
        cert = Path(folder) / "test.pem"
        private = Path(folder) / "test.key"
        subprocess.run([
            "openssl", "req", "-x509", "-nodes", "-newkey", "rsa:2048", "-days", "1",
            "-subj", "/CN=" + name, "-addext", "subjectAltName=IP:" + ip,
            "-keyout", private, "-out", cert,
        ], stderr=subprocess.PIPE, timeout=20, check=True)
        cli("run", "--rm", "-i", "--pull=never", "--network=none", "-v", ca_volume + ":/certs",
            "alpine:3.20", "sh", "-ec", "cat > /certs/ca-certificates.crt", data=cert.read_bytes())
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w") as archive:
            archive.add(cert, "test.pem")
            archive.add(private, "test.key")
            expected = tarfile.TarInfo("expected")
            expected.mode, expected.size = 0o600, len(key)
            archive.addfile(expected, io.BytesIO(key.encode()))
            archive.addfile(tarfile.TarInfo("start"))
    cli("cp", "-", name + ":/tmp", data=buf.getvalue())
    for _ in range(15):
        if cli("logs", name) == "ready":
            return "https://" + ip + ":9200"
        time.sleep(0.5)
    raise AssertionError("TLS fixture did not become ready")


def check_elasticsearch(request, endpoint, admin, operator, host):
    if not __debug__ or cli("info", "-f", "{{.ID}}") != host:
        raise RuntimeError("Use Python assertions and the Agent's Docker daemon")
    if cli("ps", "-aq", "--filter", "name=^/portainer-vector$"):
        raise RuntimeError("Use a disposable host without a managed Vector")
    image = os.getenv("PORTAINER_TEST_VECTOR_IMAGE", "timberio/vector:0.63.0-alpine")
    cli("image", "inspect", image, "-f", "{{.Id}}")
    project = "elastic-smoke-" + uuid.uuid4().hex[:10]
    network, ca, receiver = project + "-net", project + "-ca", project + "-tls"
    maps = "/stacks/log-mappings"
    env = f"?environmentId={endpoint}"
    settings = maps + "/elasticsearch" + env
    key = base64.b64encode(("fixture:" + secrets.token_urlsafe(32)).encode()).decode()
    collector = stack = None

    def api(method, path, body=None, expected=200):
        result = request(method, path, body, admin, expected)
        assert key not in json.dumps(result), "An API response exposed the test key"
        return result

    def detail():
        return api("GET", maps + env + "&detail=1")

    def update(action, **props):
        current = detail()
        change = dict(Version=current["Config"]["Version"], Action=action, SourceID=source["ID"], **props)
        return api("PUT", maps + env, change)

    try:
        cli("network", "create", "--internal", network)
        cli("volume", "create", ca)
        url = start_receiver(receiver, network, ca, key)
        runtime = dict(Network=network, Mounts=[
            dict(Type="volume", Source=ca, Target="/etc/ssl/certs", ReadOnly=True)
        ], Env=[dict(Name="SSL_CERT_FILE", Value="/etc/ssl/certs/ca-certificates.crt")])
        params = urllib.parse.urlencode(dict(action="install", hostId=host, image=image))
        collector = api("POST", maps + "/collector" + env + "&" + params, runtime)
        assert collector["Running"] and collector["SyncState"] == "Synced"
        vector = collector["ContainerID"]
        # Two replicas with the same service and the same application log.
        spec = dict(image="alpine:3.20", command=["sleep", "600"], pull_policy="never",
                    network_mode="none", deploy=dict(replicas=2))
        stack = api("POST", f"/stacks/create/standalone/string?endpointId={endpoint}",
                    dict(Name=project, StackFileContent=json.dumps(dict(services=dict(web=spec))), Env=[]))
        for _ in range(25):
            source = next((s for s in detail()["Sources"] if s["Name"] == project), None)
            if source and len(source["Containers"]) == 2:
                break
            time.sleep(1)
        else:
            raise AssertionError("Expected two managed stack replicas")
        chosen, ignored = [replica["ID"] for replica in source["Containers"]]

        for method in ["GET", "PUT", "POST"]:
            request(method, settings, None if method == "GET" else {}, operator, expected=403)
        initial = api("GET", settings)
        assert initial["Managed"] and not initial["Configured"] and not initial["Locked"]
        target = dict(Version=initial["Version"], Name="Smoke", Endpoint=url,
                      IndexPrefix="checkout", APIKey=True, Key=key)
        saved = api("PUT", settings, target)
        assert saved["Configured"] and saved["APIKey"] and saved["Endpoint"] == url
        assert api("GET", settings) == saved
        api("PUT", settings, dict(Version=initial["Version"], Remove=True), expected=409)
        assert api("POST", settings, dict(Version=saved["Version"]))["OK"]
        assert cli("logs", receiver).splitlines() == ["ready", "health"]
        assert key not in cli("inspect", vector)
        files = cli("exec", vector, "find", "/config", "-name", "elastic-*.json").splitlines()
        assert len(files) == 1 and cli("exec", vector, "stat", "-c", "%a", files[0]) == "600"

        fields = [dict(Source="app." + field, Name=alias, Type=kind, Enabled=True)
                  for field, alias, kind in [("status", "http_status", "integer"),
                                             ("duration", "duration_ms", "number"),
                                             ("ok", "success", "boolean"),
                                             ("note", "description", "string")]]
        mapping = dict(Parser="text", Service="web", ContainerIDs=[chosen],
                       Format=dict(Codec="JSONL", Separator=",", Fields=fields),
                       Filter=dict(Mode="AND", Conditions=[
                           dict(Source="app.user", Operator="equals", Value="app_a")]))
        binding = detail()["Elasticsearch"]["Binding"]
        result = update("start-search", Kind="Elasticsearch", Binding=binding, Definition=mapping)
        rule = result["Rules"][-1]
        assert rule["Definition"]["ContainerIDs"] == [chosen]
        assert key not in cli("exec", vector, "cat", "/config/managed.json")
        assert api("GET", settings)["Active"]
        api("PUT", settings, dict(Version=saved["Version"], Remove=True), expected=409)
        row = next(item for item in api("GET", maps + env)["Items"] if item["ID"] == rule["ID"])
        assert [c["ID"] for c in row["Containers"]] == [chosen]
        time.sleep(2)
        for container, user, code in [(ignored, "app_a", 503), (chosen, "app_b", 502), (chosen, "app_a", 201)]:
            line = f'INFO user={user} status={code} duration=12.5 ok=true note="order placed" private=omit'
            cli("exec", container, "sh", "-c", 'echo "$1" > /proc/1/fd/1', "sh", line)
        for _ in range(25):
            if len(cli("logs", receiver).splitlines()) > 2:
                break
            time.sleep(1)
        else:
            raise AssertionError("No Bulk request arrived at the TLS receiver")
        update("stop", ID=rule["ID"])
        ready, health, bulk = cli("logs", receiver).splitlines()
        assert (ready, health) == ("ready", "health")
        meta, doc = json.loads(bulk)
        assert meta["index"]["_index"].startswith(f"checkout-env-{endpoint}-")
        assert meta["index"]["_id"] and doc["@timestamp"]
        assert doc["environment_id"] == endpoint and doc["stack_id"] == stack["Id"]
        assert doc["container_id"] == chosen and doc["service"] == "web"
        assert doc["http_status"] == 201 and doc["duration_ms"] == 12.5
        assert doc["success"] is True and doc["description"] == "order placed"
        assert "message" not in doc and "omit" not in bulk and "app_a" not in bulk
        stopped = api("GET", settings)
        assert not stopped["Active"]
        assert not api("PUT", settings, dict(Version=stopped["Version"], Remove=True))["Configured"]
        assert not cli("exec", vector, "find", "/config", "-name", "elastic-*.json")
    finally:
        if stack:
            request("DELETE", f"/stacks/{stack['Id']}?endpointId={endpoint}", token=admin, expected=204)
        if collector:
            cli("rm", "-f", collector["ContainerID"])
            volume = collector["Volume"]
            cli("volume", "rm", volume, volume + "-config", volume + "-data")
        cli("rm", "-f", receiver)
        cli("volume", "rm", ca)
        cli("network", "rm", network)
