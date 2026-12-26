"""Observe real HTTP and TCP sessions via Docker Local and a Portainer Agent.

Run on a disposable Linux Docker host without a managed gateway. Set
PORTAINER_TEST_IMAGE and optionally PORTAINER_TEST_AGENT_IMAGE. Preload
python:3.13-alpine, orggem/portainer-haproxy:3.4.9, orggem/portainer-dpa:3.4.9
and orggem/traffic-helper:1. The test gateway and target bind to loopback.

For an isolated nested daemon the outer engine starts the test harness. Set
FLOW_ENGINE_VOLUME to the volume containing its docker.sock and
FLOW_ENGINE_NETWORK to container:<daemon> for the fixture's loopback.
"""

import json
import os
import secrets
import subprocess
import time
import urllib.error
import urllib.request
import uuid

from agent_ping_smoke import docker


# Run both the origin and load generator on the gateway host's loopback.
ORIGIN = """
from http.server import BaseHTTPRequestHandler, HTTPServer
from socket import socket

class Server(BaseHTTPRequestHandler):
    def do_GET(self):
        status = int(self.path.split('/')[1])
        self.send_response(status)
        self.end_headers()
        self.wfile.write(b'flow fixture')

    def log_message(self, *args):
        pass

origin = HTTPServer(('127.0.0.1', 0), Server)
listeners = [socket(), socket()]
for sock in listeners:
    sock.bind(('127.0.0.1', 0))
print(origin.server_port, *(s.getsockname()[1] for s in listeners), flush=True)
for sock in listeners:
    sock.close()
origin.serve_forever()
"""

REQUESTS = """
import http.client
import sys

for arg in sys.argv[1:]:
    port, host, status = arg.split(',')
    client = http.client.HTTPConnection('127.0.0.1', int(port), timeout=6)
    client.request('GET', '/' + status + '/private-marker', headers={'Host': host})
    response = client.getresponse()
    assert response.status == int(status), response.status
    assert response.read() == b'flow fixture'
    client.close()
"""


def exercise(api, endpoint, sibling, operator, fixture, ports):
    origin, http, tcp = ports
    path = f"/endpoints/{endpoint}"
    observed = path + "/topology/observed"
    traffic = path + "/traffic/"
    api("GET", observed, token=operator, expected=403)
    api("GET", path + "/topology?layers=history", token=operator, expected=403)
    api("GET", observed + "?window=10", expected=400)
    assert api("GET", observed)["Status"] == "not_installed"

    def action(view, op, **params):
        base = {"HostID": view["HostID"], "Generation": view["Generation"]}
        return api("POST", traffic + op, {**base, **params})

    gateway = {"Address": "127.0.0.1", "NetworkMode": "host", "Port": http}
    targets = [{"Address": "127.0.0.1", "Port": origin}]
    proxies = [
        {"ID": "logged", "Kind": "http_shared", "Host": "flow.test", "Path": "/",
         "AccessLog": True, "Targets": targets},
        {"ID": "silent", "Kind": "http_shared", "Host": "silent.test", "Path": "/",
         "AccessLog": False, "Targets": targets},
        {"ID": "session", "Kind": "tcp_dedicated", "ListenPort": tcp,
         "AccessLog": True, "Targets": targets},
    ]
    view = api("GET", traffic + "gateway")
    check = action(view, "gateway/actions", Action="preflight", Gateway=gateway)
    view = action(view, "gateway/actions", Action="install", Gateway=gateway, Verified=check["Pair"])
    try:
        assert api("GET", observed)["Status"] == "disabled"
        view = action(view, "apply", Routes=[], Proxies=proxies)
        assert view["Status"] == "Synced"
        revision = view["Applied"]["Number"]
        time.sleep(2)  # The second containing the reload is excluded.
        docker("exec", fixture, "python", "-c", REQUESTS,
               f"{http},flow.test,200", f"{http},flow.test,404",
               f"{http},flow.test,500", f"{http},silent.test,200", f"{tcp},flow.test,200")
        time.sleep(1.1)  # The sample omits the current, incomplete second.
        sample = api("GET", observed + "?window=60")
        assert sample["EndpointID"] == endpoint and sample["Revision"] == revision
        assert sample["Status"] == "ok", (sample["Status"], sample["Skipped"])
        assert sample["Window"] == 60 and 0 < sample["SampledAt"] - sample["From"] <= 60
        assert not sample["Truncated"] and not sample["Skipped"]
        serialized = json.dumps(sample)
        assert all(k not in serialized for k in (
            "127.0.0.1", "private-marker", "client_ip", "flow.test", "Token",
            "HeaderValue", "duration_ms", "method", "backend",
        ))
        rows = sample["Routes"]
        assert len(rows) == 3
        http_row, silent, session = rows
        assert http_row["Enabled"] and not http_row["TCP"]
        assert [http_row[k] for k in ("Count", "Http2xx", "Http4xx", "Http5xx")] == [3, 1, 1, 1]
        assert http_row["DurationCount"] == 3 and http_row["Bytes"] > 0
        assert sample["From"] <= http_row["LastSeen"] < sample["SampledAt"]
        assert not silent["Enabled"] and silent["Count"] == 0
        assert session["TCP"] and session["Count"] == 1 and session["Http2xx"] == 0
        assert api("GET", f"/endpoints/{sibling}/topology/observed")["Status"] == "not_installed"

        summary = api("GET", path + "/topology?layers=traffic,history")
        assert summary["Traffic"]["Revision"] == revision
        assert [r["Revision"] for r in summary["History"][:2]] == [revision, revision - 1]
        assert {r["ID"] for r in rows} == {r["ID"] for r in summary["Traffic"]["Routes"]}
        assert "History" not in api("GET", path + "/topology")
        current = api("GET", traffic + "gateway")
        assert all(view[field] == current[field] for field in ("Generation", "Version", "Applied", "Pair"))

        # Keep the HTTP backend ID while applying a new revision. No old traffic
        # should cross that boundary, even for the maximum requested window.
        view = action(view, "apply", Routes=[], Proxies=proxies[:1])
        time.sleep(2)
        fresh = api("GET", observed + "?window=3600")
        assert fresh["Status"] == "ok" and fresh["Revision"] == revision + 1
        assert fresh["Routes"][0]["ID"] == http_row["ID"] and fresh["Routes"][0]["Count"] == 0

        # The configuration remains available when the data source is stopped.
        view = action(view, "gateway/actions", Action="stop")
        assert api("GET", observed)["Status"] == "not_synced"
        assert api("GET", path + "/topology?layers=traffic")["Traffic"]["Revision"] == revision + 1
    finally:
        current = api("GET", traffic + "gateway")
        assert current["Pair"]["Proxy"] == view["Pair"]["Proxy"]
        if not current["Running"]:
            current = action(current, "gateway/actions", Action="start")
        if current["Applied"].get("Proxies"):
            current = action(current, "apply", Routes=[], Proxies=[])
        action(current, "gateway/actions", Action="remove")


def main():
    project = "map-flow-" + uuid.uuid4().hex[:12]
    setup = secrets.token_hex(32)
    admin = ""
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def api(method, path, payload=None, token=None, expected=200):
        headers = {"Content-Type": "application/json"}
        if path == "/users/admin/init":
            headers["X-Setup-Token"] = setup
        if token or admin:
            headers["Authorization"] = "Bearer " + (token or admin)
        data = None if payload is None else json.dumps(payload).encode()
        if path == "/endpoints":
            boundary = uuid.uuid4().hex
            headers["Content-Type"] = "multipart/form-data; boundary=" + boundary
            data = ("".join(
                f'--{boundary}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'
                for k, v in payload.items()
            ) + f"--{boundary}--\r\n").encode()
        req = urllib.request.Request(base + "/api" + path, data=data, headers=headers, method=method)
        try:
            with opener.open(req, timeout=135) as response:
                code, result = response.status, response.read()
        except urllib.error.HTTPError as error:
            code, result = error.code, error.read()
        assert code == expected, f"{method} {path}: got HTTP {code}, expected {expected}"
        return json.loads(result) if code == 200 else None

    agent, server, fixture = (project + suffix for suffix in ("-agent", "-server", "-origin"))
    socket_volume = os.environ.get("FLOW_ENGINE_VOLUME")
    mount = socket_volume + ":/var/run" if socket_volume else "/var/run/docker.sock:/var/run/docker.sock"
    try:
        docker("network", "create", project)
        docker("run", "--pull=never", "-d", "--network", os.getenv("FLOW_ENGINE_NETWORK", "host"),
               "--name", fixture, "python:3.13-alpine", "python", "-c", ORIGIN)
        docker("run", "--pull=never", "-d", "--name", agent, "--network", project, "-v", mount,
               os.getenv("PORTAINER_TEST_AGENT_IMAGE", "portainer/agent:2.45.6"))
        docker("run", "--pull=never", "-d", "--name", server, "--network", project, "-v", mount,
               "-p", "127.0.0.1::9000", "--tmpfs", "/data", "-e", "NO_PROXY=" + agent,
               os.environ["PORTAINER_TEST_IMAGE"], "--http-enabled", "--setup-token", setup)
        ports = tuple(map(int, docker("logs", fixture).split()))
        base = "http://" + docker("port", server, "9000/tcp")
        for _ in range(60):
            try:
                api("GET", "/status")
                break
            except OSError:
                time.sleep(1)
        else:
            raise AssertionError("Portainer startup failed")

        credentials = {"Username": "admin", "Password": secrets.token_urlsafe(24)}
        api("POST", "/users/admin/init", credentials)
        admin = api("POST", "/auth", credentials)["jwt"]
        credentials = {"Username": "operator", "Password": secrets.token_urlsafe(24)}
        user = api("POST", "/users", {**credentials, "Role": 2})
        operator = api("POST", "/auth", credentials)["jwt"]
        local = api("POST", "/endpoints", {"Name": "Local", "EndpointCreationType": "1"})["Id"]
        remote = api("POST", "/endpoints", {
            "Name": "Agent", "EndpointCreationType": "2", "URL": f"tcp://{agent}:9001",
            "TLS": "true", "TLSSkipVerify": "true", "TLSSkipClientVerify": "true",
        })["Id"]
        for endpoint, sibling, label in [(local, remote, "Local"), (remote, local, "Agent")]:
            api("PUT", f"/endpoints/{endpoint}", {
                "UserAccessPolicies": {str(user["Id"]): {"RoleId": 5, "StandaloneRole": "operator"}},
            })
            exercise(api, endpoint, sibling, operator, fixture, ports)
            print(label, "passed: HTTP 200/404/500, TCP, logging off, history, RBAC, isolation and stop")
    finally:
        for name in (server, agent, fixture):
            subprocess.run(["docker", "rm", "-fv", name], capture_output=True, timeout=30)
        subprocess.run(["docker", "network", "rm", project], capture_output=True, timeout=30)


if __name__ == "__main__":
    main()
