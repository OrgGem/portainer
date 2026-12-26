"""Exercise a combined Agent + Vector and a separate Vector on a disposable host.

Run TEST_EXTERNAL_VECTOR=1 PORTAINER_TEST_IMAGE=... python3 log_external_smoke.py
on an empty Linux Docker daemon with direct bridge access. Preload the server
image, alpine:3.20, PORTAINER_TEST_AGENT_IMAGE and PORTAINER_TEST_VECTOR_IMAGE.
Set PORTAINER_TEST_COMBINED_IMAGE to test a prebuilt combined Agent/Vector
image with its default entrypoint. Otherwise the first case copies the Agent
binary into a stopped Vector fixture. All traffic stays on internal networks.
"""
from datetime import datetime, timedelta, timezone
import base64
import hashlib
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid


BOOTSTRAP = '{"data_dir":"/var/lib/vector","timezone":"UTC","sources":{"init":{"type":"internal_metrics"}},"sinks":{"idle":{"type":"blackhole","inputs":["init"]}}}'
SOCKET = "/var/run/docker.sock:/var/run/docker.sock:ro"
AGENT = os.getenv("PORTAINER_TEST_AGENT_IMAGE", "portainer/agent:2.45.6")
VECTOR = os.getenv("PORTAINER_TEST_VECTOR_IMAGE", "timberio/vector:0.63.0-alpine")
COMBINED = os.getenv("PORTAINER_TEST_COMBINED_IMAGE")


def docker(*args, stdin=None):
    return subprocess.check_output(["docker", *args], text=True, input=stdin, timeout=120).strip()


def ip(container):
    return docker("inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", container)


def exercise(combined, directory):
    project = "external-vector-" + uuid.uuid4().hex[:10]
    mode = "combined + named volumes" if combined else "sidecar + bind mounts"
    containers, volumes = [], []
    admin = None
    setup = secrets.token_hex(32)
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def api(method, path, payload=None, expected=200, token=None):
        headers = {"Content-Type": "application/json"}
        if admin:
            headers["Authorization"] = "Bearer " + (token or admin)
        if path == "/users/admin/init":
            headers["X-Setup-Token"] = setup
        if path == "/endpoints":
            boundary = uuid.uuid4().hex
            headers["Content-Type"] = "multipart/form-data; boundary=" + boundary
            data = ("".join(f'--{boundary}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'
                            for k, v in payload.items()) + f"--{boundary}--\r\n").encode()
        else:
            data = None if payload is None else json.dumps(payload).encode()
        request = urllib.request.Request(base + path, headers=headers, data=data, method=method)
        try:
            with client.open(request, timeout=120) as response:
                status, body = response.status, response.read()
        except urllib.error.HTTPError as error:
            status, body = error.code, error.read()
        assert status == expected, f"{method} {path}: expected {expected}, got {status}: {body[:300]!r}"
        return json.loads(body) if body[:1] in (b"{", b"[") else body

    def create(*args, run=True):
        cid = docker("create", "--pull=never", "--network", project, *args)
        containers.append(cid)
        if run:
            docker("start", cid)
        return cid

    def volume(name):
        source = docker("volume", "create", project + "-" + name)
        volumes.append(source)
        return source

    def store(name):
        if combined:
            return volume(name)
        path = Path(directory) / name
        path.mkdir()
        return str(path)

    def action(name, body=None, cid=None, **kwargs):
        params = urllib.parse.urlencode(dict(action=name, hostId=host, containerId=cid or vector))
        return api("POST", collector + "&" + params, body, **kwargs)

    def update(name, **fields):
        current = api("GET", maps + env + "&detail=1")["Config"]
        body = dict(Version=current["Version"], Action=name, **fields)
        return api("PUT", maps + env, body)

    def runtime():
        # Do not depend on docker top, which requires cgroup access.
        processes = docker("exec", vector, "sh", "-ec",
                           'for p in /proc/[0-9]*; do if [ "$(cat "$p/comm")" = vector ]; then '
                           'cut -d" " -f1,22 "$p/stat"; fi; done')
        assert processes
        if not combined:
            # The operator's own pipeline keeps serving while routes are paused.
            metrics = docker("exec", vector, "wget", "-Y", "off", "-qO-", "http://127.0.0.1:18471/metrics")
            assert "started_total" in metrics
        return processes, docker("inspect", "-f", "{{.State.StartedAt}} {{json .Mounts}}", vector, agent)

    def config():
        return docker("exec", vector, "cat", "/config/managed.json")

    docker("network", "create", "--internal", project)
    try:
        settings, data, exports = store("settings"), store("queue"), store("history")
        docker("run", "--rm", "--pull=never", "--network=none", "-v", settings + ":/config",
               "alpine:3.20", "sh", "-ec", 'printf %s "$1" > /config/managed.json; echo keep > /config/other',
               "sh", BOOTSTRAP)
        mounts = ["-v", SOCKET, "-v", settings + ":/config:ro", "-v", data + ":/var/lib/vector",
                  "-v", exports + ":/exports", "--label", "io.portainer.log-export.exclude=true"]
        if combined and COMBINED:
            vector = agent = create(*mounts, "-v", volume("agent") + ":/data", COMBINED)
        elif combined:
            source = create(AGENT, run=False)
            binary = str(Path(directory) / "agent")
            docker("cp", source + ":/app/agent", binary)
            vector = agent = create(*mounts, "--entrypoint", "/bin/sh", VECTOR, "-ec",
                                    "vector --config /config/managed.json --threads 1 & exec /agent", run=False)
            docker("cp", binary, agent + ":/agent")
            docker("start", agent)
        else:
            agent = create("-v", SOCKET, "-v", settings + ":/config:ro", "-v", data + ":/var/lib/vector:ro", AGENT)
            custom = Path(directory) / "original.json"
            custom.write_text(json.dumps({
                "sources": {"own": {"type": "internal_metrics", "scrape_interval_secs": 1}},
                "sinks": {"metrics": {"type": "prometheus_exporter", "inputs": ["own"], "address": "127.0.0.1:18471"}},
            }))
            vector = create(*mounts, "-v", str(custom) + ":/original.json:ro", VECTOR,
                            "--config", "/original.json", "--config", "/config/managed.json")
        address = ip(agent)
        server = create("-v", volume("server") + ":/data", "-e", "NO_PROXY=" + address, "-e", "no_proxy=" + address,
                        os.environ["PORTAINER_TEST_IMAGE"], "--http-enabled", "--setup-token", setup)
        base = "http://" + ip(server) + ":9000/api"
        for _ in range(60):
            try:
                api("GET", "/status")
                break
            except OSError:
                time.sleep(1)
        login = dict(Username="admin", Password=secrets.token_urlsafe(24))
        api("POST", "/users/admin/init", login)
        admin = api("POST", "/auth", login)["jwt"]
        creds = dict(Username="tester", Password=secrets.token_urlsafe(24))
        api("POST", "/users", dict(**creds, Role=2))
        user = api("POST", "/auth", creds)["jwt"]
        ep = api("POST", "/endpoints", dict(Name=project, EndpointCreationType=2, URL="tcp://" + address + ":9001",
                                           TLS="true", TLSSkipVerify="true", TLSSkipClientVerify="true"))["Id"]
        ping = f"/endpoints/{ep}/docker/info"
        host = docker("info", "-f", "{{.ID}}")
        assert api("GET", ping)["ID"] == host
        app = create("alpine:3.20", "sleep", "500")
        maps, env = "/stacks/log-mappings", f"?environmentId={ep}"
        collector = maps + "/collector" + env
        original = runtime()
        name = dict(Name="Lab collector")
        action("check-external", name, token=user, expected=403)
        action("check-external", name, cid=app, expected=409)
        checked = action("check-external", name)
        assert checked["External"] and checked["FileSHA"] == hashlib.sha256(BOOTSTRAP.encode()).hexdigest()
        action("connect", dict(**name, FileSHA="0" * 64), expected=409)
        assert config() == BOOTSTRAP and not api("GET", collector)["ContainerID"]
        linked = action("connect", dict(**name, FileSHA=checked["FileSHA"]))
        assert linked["Running"] and linked["SyncState"] == "Synced" and linked["ContainerID"] == vector
        action("remove", expected=409)
        current = action("sync")
        assert current["SyncState"] == "Synced" and current["ReloadCount"] > linked["ReloadCount"]
        assert current["FileSHA"] == hashlib.sha256(config().encode()).hexdigest()
        print(mode, "preflight, access, stale config, connect, sync and remove guard passed")

        # Even an operator with a direct mount must not lose edits to an automatic apply.
        def edit(body):
            docker("run", "--rm", "-i", "--pull=never", "--network=none", "-v", settings + ":/config",
                   "alpine:3.20", "sh", "-ec", "cat > /config/managed.json", stdin=body)

        verified = config()
        edited = BOOTSTRAP.replace("init", "operator")
        edit(edited)
        action("sync", expected=409)
        assert config() == edited
        edit(verified)
        restored = action("sync")
        assert restored["SyncState"] == "Synced" and restored["ReloadCount"] > current["ReloadCount"]
        assert restored["FileSHA"] == hashlib.sha256(config().encode()).hexdigest()
        print(mode, "operator edit preserved, original restored and re-acknowledged")

        # Saving a synthetic credential only writes a local file. No sink is enabled.
        settings_api = maps + "/elasticsearch" + env
        version = api("GET", settings_api)["Version"]
        key = base64.b64encode(("fixture:" + secrets.token_urlsafe(32)).encode()).decode()
        target = dict(Version=version, Name="Smoke", Endpoint="https://example.invalid",
                      IndexPrefix="sample", APIKey=True, Key=key)
        saved = api("PUT", settings_api, target)
        assert saved["APIKey"] and key not in json.dumps(saved)
        files = docker("exec", vector, "find", "/config", "-name", "elastic-*.json").splitlines()
        assert len(files) == 1 and docker("exec", vector, "stat", "-c", "%a", files[0]) == "600"
        action("disconnect", expected=409)
        api("PUT", settings_api, dict(Version=saved["Version"], Remove=True))
        assert not docker("exec", vector, "find", "/config", "-name", "elastic-*.json")
        print(mode, "Elasticsearch key install, disconnect guard and cleanup passed")

        destination = update("destination", Name="History", Kind="Host")["Destinations"][-1]
        fields = [dict(Source="app.status", Name="status", Type="integer", Enabled=True)]
        definition = dict(Path="test", DestinationID=destination["ID"], Parser="text", Stream="both",
                          TemplateID="container-archive", Format=dict(Codec="JSONL", Separator=",", Fields=fields),
                          Filter=dict(Mode="AND", Conditions=[dict(Source="app.status", Operator="regex", Value="^2")]))
        src = "container/" + app
        rule = update("save", SourceID=src, Definition=definition)["Rules"][-1]
        update("start", SourceID=src, ID=rule["ID"])
        action("disconnect", expected=409)
        before = datetime.now(timezone.utc) - timedelta(seconds=2)

        def emit(status):
            docker("exec", app, "sh", "-ec", 'echo "INFO status=$1" > /proc/1/fd/1', "sh", str(status))

        def verify(statuses):
            for _ in range(15):
                body = dict(RuleID=rule["ID"], RuleVersion=rule["Version"], ContainerID=app,
                            From=before.isoformat(), Until=datetime.now(timezone.utc).isoformat(), Limit=20)
                page = api("POST", maps + "/archive" + env, body)
                if page["Matched"] >= len(statuses):
                    break
                time.sleep(1)
            assert [json.loads(row["Line"]) for row in page["Entries"]] == [dict(status=s) for s in statuses], page

        time.sleep(2)
        emit(500)
        emit(201)
        verify([201])
        paused = action("stop")
        assert paused["Paused"] and paused["Running"] and paused["SyncState"] == "Paused"
        assert "docker" not in json.loads(config())["sources"] and runtime() == original
        assert api("GET", ping)["ID"] == host
        emit(202)
        time.sleep(2)
        verify([201])
        resumed = action("start")
        assert not resumed["Paused"] and resumed["Running"] and resumed["SyncState"] == "Synced"
        time.sleep(2)
        emit(203)
        verify([203, 201])
        update("stop", SourceID=src, ID=rule["ID"])
        action("disconnect")
        assert not api("GET", collector)["ContainerID"] and api("GET", ping)["ID"] == host
        assert runtime() == original and docker("exec", vector, "cat", "/config/other") == "keep"
        assert "docker" not in json.loads(config())["sources"]
        checked = action("check-external", name)
        linked = action("connect", dict(**name, FileSHA=checked["FileSHA"]))
        assert linked["SyncState"] == "Synced" and runtime() == original
        action("disconnect")
        print(mode, "regex, typed Host archive, pause/resume, disconnect/reconnect and process identity passed")
    finally:
        for cid in reversed(containers):
            docker("rm", "-fv", cid)
        if volumes:
            docker("volume", "rm", *volumes)
        docker("network", "rm", project)


if __name__ == "__main__":
    if not __debug__ or os.getenv("TEST_EXTERNAL_VECTOR") != "1" or docker("ps", "-aq"):
        raise SystemExit("Use TEST_EXTERNAL_VECTOR=1 with assertions enabled on an empty Docker host")
    for combined in (True, False):
        with tempfile.TemporaryDirectory() as directory:
            exercise(combined, directory)
