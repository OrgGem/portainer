"""Run through vector_acceptance.sh. All writes use disposable data and synthetic SQL."""
import collections
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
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
# A private checkout may have umask 077. Give the unprivileged fixture
# containers readable test files without changing permissions in the repo.
obs = Path(binary).parent / "observability"
shutil.copytree(Path(__file__).resolve().parents[1] / "observability", obs)
for path in obs.rglob("*"):
    path.chmod(0o755 if path.is_dir() else 0o644)
maps = "/stacks/log-mappings"
setup = secrets.token_hex(32)
login = {"Username": "admin", "Password": secrets.token_urlsafe(24)}
admin = ""
base = ""
storage = os.getenv("TEST_VECTOR_STORAGE") == "1"
stress = os.getenv("TEST_VECTOR_STRESS") == "1"
# Keep the regression fixture's rapid rotation separate from the burst
# test. A 10 KiB segment can rotate before Docker streams a burst to Vector.
segment_size = os.getenv("VECTOR_STRESS_LOG_SIZE", "8m") if stress else "10k"
if segment_size not in ("10k", "8m"):
    raise SystemExit("Use VECTOR_STRESS_LOG_SIZE=10k or 8m")
outage_seconds = int(os.getenv("VECTOR_OUTAGE_SECONDS", "180"))
if stress and (not storage or not 60 <= outage_seconds <= 900):
    raise SystemExit("Use TEST_VECTOR_STORAGE=1 and 60–900 seconds of downtime")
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
        size = 10 * 1024 if segment_size == "10k" else 8 << 20
        assert all(row["JSONFileSegmentBytes"] == size for row in sample["Rows"])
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
        catalog = api(maps + f"/s3?environmentId={env}")
        target = catalog["Targets"][0]
        assert target["BatchSeconds"] == 2 and target["BatchMiB"] == 1
        binding = target["Binding"]
        assert binding == hashlib.sha256(f"{env}/Lab/pt-test-bucket/us-east-1/lab".encode()).hexdigest()
        update(env, "bind-s3", ID=dest, Binding=binding)
    rule = update(env, "save", SourceID=source, Definition=dict(**archive, DestinationID=dest))["Rules"][-1]
    update(env, "start", SourceID=source, ID=rule["ID"])
    return dest


def launch(tenant):
    loki = dict(EnvironmentID=1, Name="Review", Endpoint="https://loki.invalid",
                Tenant=tenant, GrafanaURL="http://localhost:3000",
                DatasourceUID="pt-loki", DashboardUID="pg-app-a")
    s3 = dict(EnvironmentID=1, Name="Lab", Bucket="pt-test-bucket", Region="us-east-1", Prefix="lab", BatchSeconds=2, BatchMiB=1)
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
        "-e", "PORTAINER_LOG_EXPORT_ELASTICSEARCH_TARGETS=" + json.dumps([
            dict(EnvironmentID=2, Name="Lab index", Endpoint="https://logs.example.org", IndexPrefix="orders")]),
        "-e", "PORTAINER_LOG_EXPORT_S3_TARGETS=" + json.dumps([s3, dict(s3, EnvironmentID=2)]),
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
                logging=dict(driver="json-file", options={"max-size": segment_size, "max-file": "3"}))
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
        params = urllib.parse.urlencode({"query": selector, "limit": 5000, "since": "30m"})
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
                assert not sample["Rows"] and sample["Worker"]["Written"] == (2002 if stress else 2)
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

    # Repeat full replacements, including cardinality changes. A successful
    # reload alone cannot establish that the new replicas were selected.
    stack_path = f"/stacks/{stack}?endpointId=1"
    track_pg_volume(pg)
    previous_ids = {docker("inspect", "-f", "{{.Id}}", pg)}
    for cycle, count in enumerate([2, 3, 1, 2, 1, 2] if stress else [2]):
        replicas = dict(image="alpine:latest", command=["sleep", str(600 + cycle)], network_mode="none",
                        pull_policy="never", deploy=dict(replicas=count))
        spec = json.dumps(dict(services=dict(postgres=replicas)))
        started = time.monotonic()
        api(stack_path, dict(StackFileContent=spec, Env=[], Prune=True), "PUT")

        def scaled():
            src = next(s for s in details(1)["Sources"] if s["ID"] == source)
            current = {c["ID"] for c in src["Containers"]}
            # Stack PUT dispatches deployment asynchronously. The inventory
            # also includes Created and Exited containers, whereas collector
            # routes are built only from running replicas. Check Docker before
            # the single sync, without polling Vector until the test passes.
            if len(current) != count or current.intersection(previous_ids):
                return None
            running = set(docker("ps", "--no-trunc", "-q", "--filter", "status=running",
                                 "--filter", "label=com.docker.compose.project=" + project,
                                 "--filter", "label=com.docker.compose.service=postgres").split())
            if current != running:
                print("deployment in progress", cycle, len(current), "listed,", len(running), "running")
                return None
            return current

        replaced = wait(scaled)
        status = collector(1, "sync", collector(1)["HostID"])
        print("scaled", cycle, round(time.monotonic()-started, 2), "seconds",
              {k: status.get(k) for k in ("SyncState", "Readers", "LastError", "PendingStop")})
        assert status["SyncState"] == "Synced" and status["AppliedRevision"] == status["DesiredRevision"]
        assert len(status["Readers"]) == 3 and set(status["Readers"].values()) == {count}
        assert len(status["ActiveRoutes"]) == count * 3
        for rule in status["Readers"]:
            assert {r.split("/")[-1] for r in status["ActiveRoutes"] if r.startswith(rule + "/")} == replaced
        assert state() == baseline
        if stress:
            probes = []
            for index, cid in enumerate(sorted(replaced)):
                key = f"cycle{cycle}-a-{index}"
                probes.append(key)
                for app in ("app_a", "app_b"):
                    for verb in ("UPDATE", "SELECT"):
                        line = json.dumps(dict(user=app, timestamp="2026-12-03 12:20:20.233 UTC",
                                          error_severity="LOG", message=f"duration: 1 ms  statement: {verb} calls /* {key} */"))
                        docker("exec", cid, "sh", "-c", 'echo "$1" >/proc/1/fd/1', "sh", line)
            more += probes
            wait(lambda: len(host(docker)) >= 2 * (len(expected) + len(more)))
            check(host(docker), expected + more, f"Host cycle {cycle}")
        previous_ids = replaced
    print("replacement cycles verified", cycle + 1)
    if not stress:
        verify_replica_restart(replaced, status)
        assert state() == baseline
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


def verify_replica_restart(ids, previous):
    # A stopped replica remains in the stack inventory. The confirmed graph
    # must be idle and background reconciliation must restore it after start.
    docker("stop", "-t", "1", *sorted(ids))
    idle = collector(1, "sync", previous["HostID"])
    assert idle["SyncState"] == "Synced" and not idle["Readers"] and not idle["ActiveRoutes"]
    assert set(collector(1)["BlockingRules"]) == set(previous["Readers"])
    docker("start", *sorted(ids))

    def restored():
        status = collector(1)
        if status["SyncState"] != "Synced" or status["AppliedRevision"] <= idle["AppliedRevision"]:
            return None
        return status

    active = wait(restored, 65)
    assert active["Readers"] == previous["Readers"]
    assert sorted(active["ActiveRoutes"]) == sorted(previous["ActiveRoutes"])
    print("idle graph with stopped replicas, all routes restored automatically")


def state():
    return [cli("inspect", "-f", "{{.Id}} {{.State.Pid}} {{.State.StartedAt}} {{.RestartCount}}", vector)
            for cli in (docker, remote)]


def burst(pg, source, wave, expected, agent_queries):
    # Send statement IDs on two independent daemons while both control
    # connections are down. No calls to Portainer until recovery.
    start = time.monotonic()
    for app in "ab":
        commands = "".join(
            f"UPDATE calls SET n=n+1 WHERE who=current_user /* load{wave}-{app}-{i} */;\n"
            f"SELECT n FROM calls WHERE who=current_user /* load{wave}-{app}-{i} */;\n"
            for i in range(100))
        docker("exec", "-i", "-e", "PGAPPNAME=app-" + app, pg,
               "psql", "-q", "-U", "app_" + app, "-d", "review", "-v", "ON_ERROR_STOP=1", stdin=commands)
    expected.extend(f"load{wave}-a-{i}" for i in range(100))
    first = 10000 + wave*500
    template = json.dumps(dict(user="app_a", timestamp="2026-12-03 12:20:20.233 UTC",
                               error_severity="LOG", message="duration: 1 ms  statement: SELECT %s"))
    remote("exec", source, "sh", "-ec",
           'for i in $(seq "$1" "$2"); do printf "$3\\n" "$i"; printf "$4\\n" "$i"; done > /proc/1/fd/1',
           "sh", str(first), str(first+499), template, template.replace("app_a", "app_b"))
    agent_queries.extend(f"SELECT {i}" for i in range(first, first+500))
    try:
        wait(lambda: len(host(docker)) >= 2*len(expected) and len(host(remote)) >= len(agent_queries))
    except AssertionError:
        marker = f"load{wave}-a-"
        upstream = docker("exec", pg, "cat", "/var/lib/postgresql/data/lab.json")
        print("Incomplete burst", wave, "segment", segment_size, "PostgreSQL", upstream.count(marker),
              "Docker retained", docker("logs", pg).count(marker),
              "Host", sum(marker in r["query_string"] for r in host(docker)),
              "Agent cumulative", len(host(remote)))
        raise
    check(host(docker), expected, f"Host load {wave}")
    assert collections.Counter(r["query_string"] for r in host(remote) if r["user"] == "app_a") == collections.Counter(agent_queries)
    assert len(host(remote)) == len(agent_queries)
    print("wave", wave, "1400 inputs; 700 selected; cumulative Agent", len(agent_queries),
          "seconds through verification", round(time.monotonic()-start, 2))


def outage(pg, loki, expected):
    source = remote("run", "-d", "--network=none", "alpine:latest", "sleep", "1600")
    host_dest = start_archive(2, "container/" + source, "Host")
    if storage:
        delivery(2, host_dest, 0)
    conf = details(2)["Config"]
    rule = next(r for r in conf["Rules"] if r["Definition"]["DestinationID"] == host_dest)

    def emit(i):
        line = json.dumps(dict(user="app_a", timestamp="2026-12-03 12:20:20.233 UTC",
                               error_severity="LOG", message=f"duration: 1 ms  statement: SELECT {i}"))
        remote("exec", source, "sh", "-c", 'echo "$1" >/proc/1/fd/1', "sh", line)

    before = state()
    old = [collector(i) for i in (1, 2)]
    docker("kill", "-s", "KILL", server)
    remote("stop", "-t", "3", "transport")
    offline_at = time.monotonic()
    agent_queries = ["SELECT 1"]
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
    if stress:
        for wave in range(4):
            time.sleep(max(0, offline_at + outage_seconds * wave / 4 - time.monotonic()))
            burst(pg, source, wave, expected, agent_queries)
            assert state() == before
        time.sleep(max(0, offline_at + outage_seconds - time.monotonic()))
        assert state() == before
        print("Server and Agent down", round(time.monotonic()-offline_at, 2), "seconds, stable PIDs")
    docker("start", server)
    connect(False)
    change = dict(Version=conf["Version"], Action="stop", ID=rule["ID"], SourceID=rule["SourceID"])
    saved = api(maps + "?environmentId=2&track=true", change, "PUT", (202,))
    assert collector(2)["PendingStop"]
    docker("kill", "-s", "KILL", server)
    emit(2)
    agent_queries.append("SELECT 2")
    remote("start", "transport")
    wait(lambda: len(host(remote)) == len(agent_queries))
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
    assert collections.Counter(observed) == collections.Counter(agent_queries)
    check(host(docker), expected, "Host after recovery")
    logs = docker("logs", pg)
    if segment_size == "10k":
        assert "warm-a-1 */" not in logs and "recovered-a-10 */" in logs
        print("Docker json-file rotation verified")
    else:
        # Check the source independently of Vector and all downstream sinks.
        assert logs.count("load") >= 1600
        for wave in range(4):
            for app in "ab":
                assert logs.count(f"load{wave}-{app}-") == 200
    print("two SIGKILLs, Agent offline, stop reconciled once, unchanged PIDs, segment", segment_size)


def exercise():
    pg, stack, source = postgres()
    sink, loki = sinks(stack)
    print("PostgreSQL", stack, source)
    host_dest = start_archive(1, source, "Host")
    dest = start_archive(1, source, "S3")
    update(1, "start-search", SourceID=source, Definition=mapping, Binding=details(1)["Search"]["Binding"])
    expected = workload(pg, "warm")
    wait(lambda: len(host(docker)) >= 2 * len(expected))
    # Allow one more sample after the worker has acknowledged the last write.
    time.sleep(2)
    check(host(docker), expected, "Host")
    print("sample", json.dumps(host(docker)[0]))
    if storage:
        delivery(1, host_dest, len(expected) * 2)
    wait(lambda: docker("exec", sink, "sh", "-c", "test -s /tmp/events && echo ready || true"))
    docker("exec", sink, "rm", "/tmp/block")
    outage(pg, loki, expected)
    verify_sinks(pg, source, sink, stack, dest, expected)


def agent_archive():
    """Exercise a second environment, including host-scoped keys and a retry."""
    fixture = Path(__file__).parent.resolve() / "fixtures/vector_objects.py"
    receiver = remote("run", "-d", "--network", "container:" + vector,
                      "python:3.13-alpine", "sleep", "180")
    docker("cp", str(fixture), engine + ":/tmp/objects.py")
    remote("cp", "/tmp/objects.py", receiver + ":/sink.py")
    remote("exec", "-d", receiver, "python", "/sink.py")
    source = remote("run", "-d", "--network=none", "alpine:latest", "sleep", "180")
    dest = start_archive(2, "container/" + source, "S3")
    assert "Elasticsearch" not in details(1)
    target = details(2)["Elasticsearch"]
    assert "Endpoint" not in target
    update(2, "start-search", Kind="Elasticsearch", SourceID="container/" + source,
           Binding=target["Binding"], Definition=mapping)
    for app in ("app_b", "app_a"):
        line = json.dumps(dict(user=app, timestamp="2026-12-03 12:20:20.233 UTC",
                          error_severity="LOG", message="duration: 1 ms  statement: SELECT 12"))
        remote("exec", source, "sh", "-c", 'echo "$1" >/proc/1/fd/1', "sh", line)
    def events():
        raw = remote("exec", receiver, "sh", "-c", "cat /tmp/events 2>/dev/null || true")
        return [json.loads(line) for line in raw.splitlines()]
    first = wait(events)[0]
    assert first[0] == 503
    remote("exec", receiver, "rm", "/tmp/block")
    success = wait(lambda: [e for e in events() if e[0] == 200])
    assert len(success) == 1 and success[0][1:] == first[1:]
    _, path, rows = success[0]
    assert path.startswith(f"/pt-test-bucket/lab/env-2/s3-{dest}/continuous/container-{source}/queries/")
    assert path.endswith(".jsonl.gz")
    assert [(r["user"],r["query_string"]) for r in rows] == [("app_a", "SELECT 12")]
    rule = next(r for r in details(2)["Config"]["Rules"] if r["Definition"]["DestinationID"] == dest)
    update(2, "stop", SourceID=rule["SourceID"], ID=rule["ID"])
    def bulk():
        raw = remote("exec", receiver, "sh", "-c", "cat /tmp/bulk 2>/dev/null || true")
        return [json.loads(line) for line in raw.splitlines()]
    meta, doc = wait(bulk)
    assert meta["index"]["_index"].startswith("orders-env-2-")
    assert meta["index"]["_id"] and doc["@timestamp"] and doc["container_id"] == source
    assert doc["user"] == "app_a" and doc["query_string"] == "SELECT 12"
    rule = next(r for r in details(2)["Config"]["Rules"] if r["Definition"]["TemplateID"] == "elasticsearch")
    update(2, "stop", SourceID=rule["SourceID"], ID=rule["ID"])
    print("Agent Elasticsearch verified: scoped index, App A only, bulk ID and timestamp")
    print("Agent S3 verified: scoped key, App A only, gzip, retry after 503")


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
            remove("volume", "rm", name)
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
        agent_archive()
        exercise()
    finally:
        cleanup()
