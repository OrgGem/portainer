"""Run through vector_acceptance.sh. All writes use disposable data and synthetic SQL."""
import collections
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

binary, engine = sys.argv[1:]
lab = os.environ["LAB"]
if not __debug__ or not re.fullmatch(r"pt11g-[a-f0-9]{10}", lab):
    raise SystemExit("Use vector_acceptance.sh with Python assertions enabled")
server, vector = lab + "-server", lab + "-vector"
project = lab + "-pg"
obs = Path(__file__).resolve().parents[1] / "observability"
maps = "/stacks/log-mappings"
setup = secrets.token_hex(32)
login = {"Username": "admin", "Password": secrets.token_urlsafe(24)}
admin = ""
base = ""
storage = os.getenv("TEST_VECTOR_STORAGE") == "1"
owned = []
pg_volumes = []
workers = {}


def docker(*args, stdin=None):
    return subprocess.check_output(["docker", *args], text=True, input=stdin, timeout=120).strip()


def remote(*args):
    return docker("exec", "-u", "rootless", "-e", "DOCKER_HOST=unix:///tmp/engine/docker.sock",
                  engine, "docker", *args)


def run(*args):
    cid = docker("run", "--pull=never", "-d", *args)
    owned.append(cid)
    return cid


def wait(check, seconds=45):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            value = check()
            if value:
                return value
        except (OSError, subprocess.CalledProcessError):
            pass
        time.sleep(1)
    raise AssertionError(f"timeout waiting for {check}")


def api(path, body=None, method=None, expected=(200,)):
    headers = {"Content-Type": "application/json"}
    if admin:
        headers["Authorization"] = "Bearer " + admin
    if path == "/users/admin/init":
        headers["X-Setup-Token"] = setup
    if path == "/endpoints":
        boundary = secrets.token_hex(10)
        headers["Content-Type"] = "multipart/form-data; boundary=" + boundary
        body = ("".join(f'--{boundary}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'
                        for k, v in body.items()) + f"--{boundary}--\r\n").encode()
    elif body is not None:
        body = json.dumps(body).encode()
    request = urllib.request.Request(base + "/api" + path, data=body, headers=headers, method=method)
    try:
        with urllib.request.urlopen(request, timeout=100) as response:
            status, data = response.status, response.read()
    except urllib.error.HTTPError as exc:
        status, data = exc.code, exc.read()
    assert status in expected, (path, status, data[:300])
    return json.loads(data) if data else None


def connect(first):
    global base, admin
    base = "http://" + docker("port", server, "9000/tcp")
    admin = ""
    wait(lambda: api("/status"))
    if first:
        api("/users/admin/init", login)
    admin = api("/auth", login)["jwt"]


def collector(env, action="", host="", expected=(200,)):
    path = f"{maps}/collector?environmentId={env}"
    if action:
        path += f"&action={action}&hostId={host}"
    return api(path, method="POST" if action else "GET", expected=expected)


def details(env):
    return api(f"{maps}?environmentId={env}&detail=1")


def update(env, action, **kwargs):
    version = details(env)["Config"]["Version"]
    result = api(f"{maps}?environmentId={env}&track=true", dict(Version=version, Action=action, **kwargs), "PUT")
    if action in ("start", "start-search", "stop"):
        state = collector(env)
        assert state["SyncState"] == "Synced" and state["Running"], state.get("Problem")
        assert state["AppliedRevision"] == result["Operation"]["Revision"] == state["DesiredRevision"]
    return result


fields = ["datetime", "event_action", "query_string", "status", "user"]
selection = dict(Mode="AND", Conditions=[dict(Source="app.user", Operator="equals", Value="app_a")])
mapping = dict(Parser="postgres", Filter=selection)
archive = dict(**mapping, Path="queries", Stream="both", TemplateID="postgres",
               Format=dict(Codec="JSONL", Separator=",", Fields=[
                   dict(Source="app." + k, Name=k, Type="timestamp" if k == "datetime" else "string",
                        Enabled=True) for k in fields]))


def start_worker(env, dest):
    cli = docker if env == 1 else remote
    volume = collector(env)["Volume"]
    assert cli("inspect", "-f", '{{index .Config.Labels "io.portainer.log-export.storage-worker"}}', vector) == str(env)
    directory = Path(binary).parent
    policy = directory / f"worker-{env}.json"
    policy.write_text(json.dumps(dict(EnvironmentID=env, QuotaMiB=4, Destinations={dest: 7})))
    policy.chmod(0o644)
    worker = str(directory / "logstore")
    config = str(policy)
    if env == 2:
        docker("cp", worker, engine + ":/tmp/logstore")
        docker("cp", config, engine + ":/tmp/storage.json")
        worker, config = "/tmp/logstore", "/tmp/storage.json"
    cli("run", "--rm", "--network=none", "-v", volume + ":/exports", "alpine:latest", "sh", "-ec", "chmod 0700 /exports && chown 65532:65532 /exports")
    cid = cli("run", "-d", "--network=container:" + vector, "--pid=container:" + vector, "--user=65532:65532", "--read-only", "--cap-drop=ALL",
              "-v", volume + ":/exports", "-v", worker + ":/logstore:ro",
              "-v", config + ":/etc/portainer/storage.json:ro", "alpine:latest", "/logstore", "-environment", str(env), "-manage-retention")
    if env == 1:
        owned.append(cid)
    status = json.loads(cli("exec", cid, "wget", "-Y", "off", "-qO-", "http://127.0.0.1:18686/status"))
    assert status["EnvironmentID"] == env and status["LimitBytes"] == 4 << 20
    workers[cli] = cid
    print("storage worker", env, status["RemainingBytes"], "bytes free")


def delivery(env, dest, written):
    cid = collector(env)["ContainerID"]
    query = f"?environmentId={env}&containerId={cid}"
    path = maps + "/collector/delivery" + query
    api(path + "x", expected=(409,))
    sample = api(path)
    print("delivery", env, sample)
    status = sample["Worker"]
    assert sample["MetricsAvailable"] and status["Written"] == written
    assert status["ManageRetention"] and not status["DeleteExpired"] and status["Days"][dest] == 7
    assert sample["Destinations"][dest] == "Lab Host"
    if written:
        assert len(sample["Rows"]) == 3
        assert next(row for row in sample["Rows"] if row["Kind"] == "S3")["Buffered"] == written
        assert next(row for row in sample["Rows"] if row["Kind"] == "Host")["Sent"] == written
    retention = maps + "/collector/retention" + query
    change = dict(EnvironmentID=env, DestinationID=dest, Days=10, Confirm=False, PreviewID="")
    preview = api(retention, change)
    assert not preview["Applied"] and preview["Report"]["Removed"]["Files"] == 0
    change.update(PreviewID=preview["PreviewID"], Confirm=True)
    assert api(retention, change)["Applied"]
    api(retention, change, expected=(409,))
    assert api(path)["Worker"]["Days"][dest] == 10
    print("confirmed retention", env, "old preview rejected")


def start_archive(env, source, kind):
    dest = update(env, "destination", Name="Lab " + kind, Kind=kind)["Destinations"][-1]["ID"]
    if storage and kind == "Host":
        start_worker(env, dest)
    if kind == "S3":
        binding = hashlib.sha256(b"1/Lab/pt-test-bucket/us-east-1/lab").hexdigest()
        update(env, "bind-s3", ID=dest, Binding=binding)
    rule = update(env, "save", SourceID=source, Definition=dict(**archive, DestinationID=dest))["Rules"][-1]
    update(env, "start", SourceID=source, ID=rule["ID"])
    return dest


def launch(tenant):
    loki = dict(EnvironmentID=1, Name="Review", Endpoint="https://loki.invalid",
                Tenant=tenant, GrafanaURL="http://localhost:3000",
                DatasourceUID="pt-loki", DashboardUID="pg-app-a")
    s3 = dict(EnvironmentID=1, Name="Lab", Bucket="pt-test-bucket", Region="us-east-1", Prefix="lab")
    ip = docker("inspect", "-f", "{{.NetworkSettings.Networks.bridge.IPAddress}}", engine)
    policies = []
    if storage:
        for env, cli in [(1, docker), (2, remote)]:
            policies.append(dict(EnvironmentID=env, HostID=cli("info", "-f", "{{.ID}}"), HostWorker=True,
                                 Host=dict(DiskMiB=300, WhenFull="block"), S3=dict(DiskMiB=300, WhenFull="block"),
                                 Loki=dict(DiskMiB=300, WhenFull="drop_newest")))
    run("--name", server, "-v", lab + "-data:/data", "-e", "NO_PROXY=localhost,127.0.0.1," + ip,
        "-p", "127.0.0.1::9000", "-v", "/var/run/docker.sock:/var/run/docker.sock",
        "-v", binary + ":/portainer:ro", "-e", "PORTAINER_VECTOR_HOT_RELOAD=1,2,3",
        "-e", "PORTAINER_VECTOR_STORAGE=" + json.dumps(policies),
        "-e", "PORTAINER_LOG_EXPORT_LOKI_TARGETS=" + json.dumps([loki]),
        "-e", "PORTAINER_LOG_EXPORT_S3_TARGETS=" + json.dumps([s3]),
        "portainer/portainer-ce:2.45.3", "--http-enabled", "--setup-token", setup)
    return ip


def install():
    ip = launch("portainer-review")
    connect(True)
    local = dict(Name="local", EndpointCreationType=1, URL="unix:///var/run/docker.sock")
    agent = dict(Name="agent", EndpointCreationType=2, URL="tcp://" + ip + ":9002",
                 TLS="true", TLSSkipVerify="true", TLSSkipClientVerify="true")
    hosts = []
    for env, spec, cli in [(1, local, docker), (2, agent, remote)]:
        assert api("/endpoints", spec)["Id"] == env
        host = cli("info", "-f", "{{.ID}}")
        assert host not in hosts
        hosts.append(host)
        state = collector(env, "install", host)
        assert state["HostID"] == host and state["HotReload"] and state["SyncState"] == "Synced"
        assert state["ContainerID"] == cli("inspect", "-f", "{{.Id}}", vector)
        if storage:
            assert state["Storage"]["HostWorker"] and state["Storage"]["Host"]["DiskMiB"] == 300
        print("registered", env, host, state["ContainerID"])
    assert api("/endpoints", dict(local, Name="alias"))["Id"] == 3
    conflict = collector(3, "install", hosts[0], (409,))
    print("duplicate rejected", conflict["message"])


def track_pg_volume(pg):
    # Compose may leave the original anonymous volume behind when a
    # PostgreSQL service is replaced with an image without a data mount.
    mounts = json.loads(docker("inspect", "-f", "{{json .Mounts}}", pg))
    for m in mounts:
        if m["Destination"] == "/var/lib/postgresql/data" and re.fullmatch("[a-f0-9]{64}", m.get("Name", "")):
            pg_volumes.append(m["Name"])


def postgres():
    pg = lab + "-db"
    command = """docker-entrypoint.sh postgres -c logging_collector=on -c log_destination=jsonlog \
        -c log_directory=/var/lib/postgresql/data -c log_filename=lab.log \
        -c log_min_duration_statement=0 -c log_timezone=UTC &
        until test -f /var/lib/postgresql/data/lab.json; do sleep 1; done
        exec tail -n +1 -F /var/lib/postgresql/data/lab.json"""
    spec = dict(image="postgres:17-alpine", container_name=pg, network_mode="none",
                pull_policy="never", entrypoint=["sh", "-ec", command],
                environment=dict(POSTGRES_HOST_AUTH_METHOD="trust", POSTGRES_DB="review"),
                logging=dict(driver="json-file", options={"max-size": "10k", "max-file": "3"}))
    stack = api("/stacks/create/standalone/string?endpointId=1",
                dict(Name=project, StackFileContent=json.dumps(dict(services=dict(postgres=spec))), Env=[]))
    wait(lambda: pg in docker("ps", "--format", "{{.Names}}").splitlines())
    wait(lambda: docker("exec", pg, "sh", "-c", "pg_isready -h 127.0.0.1 -U postgres || true").endswith("accepting connections"))
    docker("exec", pg, "psql", "-U", "postgres", "-d", "review", "-v", "ON_ERROR_STOP=1", "-c",
           """CREATE ROLE app_a LOGIN; CREATE ROLE app_b LOGIN;
           CREATE TABLE calls (who text primary key, n int);
           INSERT INTO calls VALUES ('app_a',0),('app_b',0);
           GRANT SELECT, UPDATE ON calls TO app_a,app_b;""")
    source = next(s for s in details(1)["Sources"] if s["Name"] == project)
    assert len(source["Containers"]) == 1
    return pg, stack["Id"], source["ID"]


def sinks(stack):
    namespace = "container:" + vector
    sink = run("--network", namespace, "-v", str(Path(__file__).parent.resolve() / "fixtures/vector_objects.py") + ":/sink.py:ro",
               "python:3.13-alpine", "python", "/sink.py")
    loki = run("--network", namespace, "-v", str(obs / "loki.yaml") + ":/etc/lab.yaml:ro",
               "-v", str(obs / "alerts") + ":/etc/portainer-rules:ro",
               "grafana/loki:3.6.7", "-config.file=/etc/lab.yaml")
    dashboard = (obs / "dashboard/pg-app-a.json").read_text().replace(r'stack=\"4\"', f'stack=\\"{stack}\\"')
    file = Path(binary).parent / "pg-app-a.json"
    file.write_text(dashboard)
    file.chmod(0o644)
    run("--network", namespace, "-v", str(file) + ":/etc/portainer-dashboards/pg-app-a.json:ro",
        "-v", str(obs / "provisioning") + ":/etc/grafana/provisioning:ro",
        "-e", "GF_AUTH_ANONYMOUS_ENABLED=true", "-e", "GF_SECURITY_DISABLE_INITIAL_ADMIN_CREATION=true",
        "-e", "GF_ANALYTICS_REPORTING_ENABLED=false", "-e", "GF_PLUGINS_PREINSTALL_DISABLED=true",
        "-e", "GF_ANALYTICS_CHECK_FOR_UPDATES=false", "grafana/grafana:12.4.2")
    return sink, loki


def workload(pg, phase, count=10):
    jobs = []
    for app in "ab":
        cmd = f"""i=0; while test $i -lt {count}; do
        i=$((i+1))
        psql -h 127.0.0.1 -U app_{app} -d review -v ON_ERROR_STOP=1 \
          -c "UPDATE calls SET n=n+1 WHERE who=current_user /* {phase}-{app}-$i */" \
          -c "SELECT n FROM calls WHERE who=current_user /* {phase}-{app}-$i */"
        sleep 0.2
        done"""
        jobs.append(run("--network", "container:" + pg, "-e", "PGAPPNAME=app-" + app,
                        "postgres:17-alpine", "sh", "-ec", cmd))
    for job in jobs:
        assert docker("wait", job) == "0"
        docker("rm", "-v", job)
        owned.remove(job)
    return [f"{phase}-a-{i}" for i in range(1, count + 1)]


def host(cli):
    # Directory iteration order may put the new UTC hour before the old one.
    text = cli("exec", workers.get(cli, vector), "sh", "-ec",
               "find /exports -type f -name '*.jsonl' | sort | while read -r file; do cat \"$file\"; done")
    return [json.loads(line) for line in text.splitlines()]


def check(rows, expected, kind, *, loki=False):
    got = collections.Counter()
    for row in rows:
        if loki:
            assert row["application_name"] == "app-a" and row["dbname"] == "review", row
        else:
            assert set(row) == set(fields), row
        assert row["user"] == "app_a" and row["status"] == "success" and row["datetime"].endswith("Z"), row
        marker = re.search(r"/\* (\S+) \*/", row["query_string"])
        assert marker, row
        assert row["event_action"] == row["query_string"].split()[0], row
        got[marker[1], row["event_action"]] += 1
    want = collections.Counter((key, verb) for key in expected for verb in ("UPDATE", "SELECT"))
    assert got == want, (kind, want - got, got - want)
    print(kind, sum(got.values()), "exact SQL events, App B excluded")


def fetch(sink, path, tenant="portainer-review"):
    script = """import sys,urllib.request
request=urllib.request.Request('http://127.0.0.1:'+sys.argv[1],headers={'X-Scope-OrgID':sys.argv[2]})
with urllib.request.urlopen(request, timeout=5) as res:
    print(res.read().decode())
"""
    return json.loads(docker("exec", sink, "python", "-c", script, path, tenant))


def verify_sinks(pg, source, sink, stack, dest, expected):
    def objects():
        events = docker("exec", sink, "cat", "/tmp/events")
        return [json.loads(line) for line in events.splitlines()]

    def delivered():
        return [row for status, _, batch in objects() if status == 200 for row in batch]

    wait(lambda: len(delivered()) >= len(expected)*2, 75)
    check(delivered(), expected, "S3 PUT")
    events = objects()
    assert events[0][0] == 503 and any(e[0] == 200 and e[1:] == events[0][1:] for e in events)
    for _, path, _ in events:
        assert path.startswith(f"/pt-test-bucket/lab/env-1/s3-{dest}/continuous/stack-{stack}/queries/"), path
        assert re.search(r"/\d{4}/\d\d/\d\d/\d\d/[^/]+\.jsonl.gz$", path), path
    print("S3 requests", collections.Counter(e[0] for e in events))
    selector = f'{{environment="1",stack="{stack}",service="postgres",stream="stdout"}}'
    dashboard = fetch(sink, "3000/api/dashboards/uid/pg-app-a")["dashboard"]
    expression = next(t["expr"] for p in dashboard["panels"] for t in p.get("targets", [])
                      if "line_format" in t["expr"])
    assert expression.startswith(selector), expression

    def query(selector, grafana=False, tenant="portainer-review"):
        base = "3000/api/datasources/proxy/uid/pt-loki" if grafana else "3100"
        params = urllib.parse.urlencode({"query": selector, "limit": 1000, "since": "10m"})
        data = fetch(sink, base + "/loki/api/v1/query_range?" + params, tenant)
        return [v[1] for stream in data["data"]["result"] for v in stream["values"]]

    wait(lambda: len(query(selector)) >= len(expected)*2)
    old_rows = collections.Counter(query(selector))
    rows = [json.loads(line) for line in old_rows.elements()]
    check(rows, expected, "Loki", loki=True)
    assert not query(selector, tenant="other")
    panel = query(expression, grafana=True)
    assert sorted(s.split("   ")[-1] for s in panel) == sorted(r["query_string"] for r in rows), panel[:2]
    print("query", expression)
    print("Grafana", dashboard["uid"], len(panel), "events via provisioned datasource")

    if storage:
        for env in (1, 2):
            cid = collector(env)["ContainerID"]
            path = f"{maps}/collector/delivery?environmentId={env}&containerId={cid}"
            sample = api(path)
            print("after recovery", env, [(r["Kind"], r["Sent"], r["Buffered"]) for r in sample["Rows"]])
            assert list(sample["Worker"]["Days"].values()) == [10]
            if env == 2:
                assert not sample["Rows"] and sample["Worker"]["Written"] == 2
            else:
                assert sample["Worker"]["Written"] == len(expected) * 2

    # Changing the operator's tenant requires renewed approval. A new server
    # uses the same database and collector registration.
    previous = details(1)
    search = next(r for r in previous["Config"]["Rules"] if r["Definition"]["TemplateID"] == "loki")
    baseline = state()
    docker("stop", "-t", "10", server)
    docker("rename", server, server + "-old")
    launch("other")
    connect(False)
    assert previous["Search"]["Binding"] != details(1)["Search"]["Binding"]
    wait(lambda: len(collector(1)["ActiveRoutes"] or []) == 2)
    assert search["ID"] not in collector(1)["Readers"]
    expected += workload(pg, "unapproved", 2)
    wait(lambda: len(host(docker)) == len(expected) * 2)
    update(1, "stop", SourceID=source, ID=search["ID"])
    update(1, "start-search", SourceID=source, Definition=mapping, Binding=details(1)["Search"]["Binding"])
    more = workload(pg, "approved", 3)
    wait(lambda: len(query(selector, tenant="other")) >= 2 * len(more))
    check([json.loads(line) for line in query(selector, tenant="other")], more, "New Loki tenant", loki=True)
    assert collections.Counter(query(selector)) == old_rows
    assert state() == baseline
    check(host(docker), expected + more, "Host after tenant switch")

    # Replace the PostgreSQL service with two quiet replicas to test discovery
    # independently of the previous SQL dataset and of log traffic.
    stack_path = f"/stacks/{stack}?endpointId=1"
    replicas = dict(image="alpine:latest", command=["sleep", "300"], network_mode="none",
                    pull_policy="never", deploy=dict(replicas=2))
    spec = json.dumps(dict(services=dict(postgres=replicas)))
    track_pg_volume(pg)
    api(stack_path, dict(StackFileContent=spec, Env=[], Prune=True), "PUT")
    def scaled():
        src = next(s for s in details(1)["Sources"] if s["ID"] == source)
        return src["Containers"] if len(src["Containers"]) == 2 else None
    replaced = wait(scaled)
    status = collector(1, "sync", collector(1)["HostID"])
    print("scaled", {k: status.get(k) for k in ("SyncState", "Readers", "LastError", "ActiveRoutes", "PendingStop")})
    assert status["SyncState"] == "Synced"
    assert len(status["Readers"]) == 3 and set(status["Readers"].values()) == {2}
    assert {r.rsplit("/", 1)[1] for r in status["ActiveRoutes"]} == {c["ID"] for c in replaced}
    print("two replacement replicas, six verified routes")
    api(stack_path, method="DELETE", expected=(204,))
    wait(lambda: all(s["ID"] != source for s in details(1)["Sources"]))
    status = collector(1, "sync", status["HostID"])
    assert not status["ActiveRoutes"] and not status["Readers"]
    for rule in details(1)["Config"]["Rules"]:
        if rule["EnabledBy"]:
            update(1, "stop", SourceID=source, ID=rule["ID"])
        update(1, "delete", SourceID=source, ID=rule["ID"])
    assert not collector(1).get("BlockingRules")
    assert state() == baseline
    api("/endpoints/1", method="DELETE", expected=(409,))
    print("deleted stack, removed orphan rules, environment deletion blocked with registered collector")


def state():
    return [cli("inspect", "-f", "{{.Id}} {{.State.Pid}} {{.State.StartedAt}} {{.RestartCount}}", vector)
            for cli in (docker, remote)]


def outage(pg, loki, expected):
    source = remote("run", "-d", "--network=none", "alpine:latest", "sleep", "500")
    host_dest = start_archive(2, "container/" + source, "Host")
    if storage:
        delivery(2, host_dest, 0)
    conf = details(2)["Config"]
    rule = conf["Rules"][0]

    def emit(i):
        line = json.dumps(dict(user="app_a", timestamp="2026-12-03 12:20:20.233 UTC",
                               error_severity="LOG", message=f"duration: 1 ms  statement: SELECT {i}"))
        remote("exec", source, "sh", "-c", 'echo "$1" >/proc/1/fd/1', "sh", line)

    before = state()
    old = [collector(i) for i in (1, 2)]
    docker("kill", "-s", "KILL", server)
    remote("stop", "-t", "3", "transport")
    emit(1)
    docker("kill", "-s", "STOP", loki)
    try:
        expected += workload(pg, "offline")
        wait(lambda: len(host(docker)) >= 2 * len(expected))
        check(host(docker), expected, "Host during outage")
        assert [r["query_string"] for r in host(remote)] == ["SELECT 1"]
        assert state() == before
    finally:
        docker("kill", "-s", "CONT", loki)
    docker("start", server)
    connect(False)
    change = dict(Version=conf["Version"], Action="stop", ID=rule["ID"], SourceID=rule["SourceID"])
    saved = api(maps + "?environmentId=2&track=true", change, "PUT", (202,))
    assert collector(2)["PendingStop"]
    docker("kill", "-s", "KILL", server)
    emit(2)
    remote("start", "transport")
    wait(lambda: len(host(remote)) == 2)
    docker("start", server)
    connect(False)
    token = saved["Operation"]["ID"]

    def recovered():
        result = api(maps + "/collector?environmentId=2&requestId=" + token)
        return result if result["SyncState"] == "Synced" and not result.get("PendingStop") else None

    latest = wait(recovered, 65)
    for mark, status in [("before", old[1]), ("after", latest)]:
        print(mark, {k: status[k] for k in ("AppliedRevision", "ReloadCount", "FileSHA", "SyncState")})
    assert latest["Request"] == saved["Operation"]
    assert latest["AppliedRevision"] == latest["DesiredRevision"] == saved["Operation"]["Revision"]
    assert latest["ReloadCount"] == old[1]["ReloadCount"] + 1
    assert collector(1)["OperationID"] == old[0]["OperationID"]
    assert state() == before
    emit(3)
    expected += workload(pg, "recovered")
    wait(lambda: len(host(docker)) >= 2 * len(expected))
    observed = [r["query_string"] for r in host(remote)]
    assert observed == ["SELECT 1", "SELECT 2"], observed
    check(host(docker), expected, "Host after recovery")
    # The json-file driver has discarded the earliest workload. The independent
    # collector must already have delivered it, without replaying it on recovery.
    logs = docker("logs", pg)
    assert "warm-a-1 */" not in logs and "recovered-a-10 */" in logs
    print("two SIGKILLs, Agent offline, stop reconciled once, unchanged PIDs, Docker logs rotated")


def exercise():
    pg, stack, source = postgres()
    sink, loki = sinks(stack)
    print("PostgreSQL", stack, source)
    host_dest = start_archive(1, source, "Host")
    dest = start_archive(1, source, "S3")
    update(1, "start-search", SourceID=source, Definition=mapping, Binding=details(1)["Search"]["Binding"])
    expected = workload(pg, "warm")
    time.sleep(4)
    check(host(docker), expected, "Host")
    print("sample", json.dumps(host(docker)[0]))
    if storage:
        delivery(1, host_dest, len(expected) * 2)
    wait(lambda: docker("exec", sink, "sh", "-c", "test -s /tmp/events && echo ready || true"))
    docker("exec", sink, "rm", "/tmp/block")
    outage(pg, loki, expected)
    verify_sinks(pg, source, sink, stack, dest, expected)


def cleanup():
    def remove(*args):
        subprocess.run(["docker", *args], stdout=subprocess.DEVNULL, check=False)
    for cid in reversed(owned):
        remove("rm", "-fv", cid)
    remove("volume", "rm", lab + "-data")
    for cid in docker("ps", "-aq", "--filter", "label=com.docker.compose.project=" + project).split():
        remove("rm", "-fv", cid)
    for name in pg_volumes:
        if name in docker("volume", "ls", "-q", "--filter", "dangling=true").splitlines():
            docker("volume", "rm", name)
    for net in docker("network", "ls", "-q", "--filter", "label=com.docker.compose.project=" + project).split():
        remove("network", "rm", net)
    for cid in docker("ps", "-aq", "--filter", "label=io.portainer.log-export." + lab).split():
        mounts = json.loads(docker("inspect", "-f", "{{json .Mounts}}", cid))
        remove("rm", "-fv", cid)
        for m in mounts:
            if re.fullmatch(r"portainer-vector-[0-9a-f-]{36}(-config|-data)?", m.get("Name", "")):
                remove("volume", "rm", m["Name"])


if __name__ == "__main__":
    try:
        install()
        exercise()
    finally:
        cleanup()
