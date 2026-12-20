"""Run TEST_AGENT_ARCHIVE=1 via agent_ping_smoke.py on a disposable Linux
Docker host with no registered Vector. Preload alpine:3.20 and the configured
PORTAINER_TEST_VECTOR_IMAGE. For an isolated daemon set TEST_AGENT_SOCKET_VOLUME
to the volume containing docker.sock and TEST_AGENT_DOCKER to its CLI wrapper.
Also set TEST_AGENT_RAW_TEXT=1 to compare raw-text samples with managed
Vector JSONL and plain .log output from the same Docker events.
"""

from datetime import datetime, timedelta, timezone
import json
import os
import subprocess
import time
import urllib.parse


def check_archive(request, endpoint, admin, operator, host):
    maps = "/stacks/log-mappings"
    env = "?environmentId=" + str(endpoint)
    archive = maps + "/archive" + env

    def cli(*args):
        return subprocess.check_output(
            [os.getenv("TEST_AGENT_DOCKER", "docker"), *args], text=True, timeout=60,
        ).strip()

    def update(action, **payload):
        config = request("GET", maps + env + "&detail=1", token=admin)["Config"]
        body = dict(Version=config["Version"], Action=action, **payload)
        return request("PUT", maps + env, body, admin)

    def new_source():
        return cli("run", "--pull=never", "-d", "--network=none", "alpine:3.20", "sleep", "300")

    def check_raw_text(container, destination, vector):
        source = "container/" + container
        line = '2026-07-01T08:35:04Z 203.0.113.7 INFO checkout status=201 order=42 note="hello world"'
        expected = dict(timestamp="2026-07-01T08:35:04Z", client_ip="203.0.113.7",
                        level="INFO", status="201", order="42", note="hello world")

        def start(target, template, codec, fields):
            definition = dict(Path="plain", DestinationID=target, Parser="text", Stream="both",
                              TemplateID=template, Format=dict(Codec=codec, Separator=",", Fields=fields))
            rule = update("save", SourceID=source, Definition=definition)["Rules"][-1]
            update("start", SourceID=source, ID=rule["ID"])
            return rule

        plain = update("destination", Name="Plain", Kind="Host")["Destinations"][-1]
        structured = start(destination, "container-archive", "JSONL", [
            dict(Source="app." + key, Name=key, Type="string", Enabled=True) for key in expected
        ])
        raw = start(plain["ID"], "raw-text", "LOG", [
            dict(Source="message", Name="message", Type="string", Enabled=True)
        ])
        time.sleep(2)
        before = datetime.now(timezone.utc) - timedelta(seconds=2)
        for message in ['"checkout wrapped"', '"checkout unfinished', line]:
            cli("exec", container, "sh", "-c", 'echo "$1" > /proc/1/fd/1', "sh", message)

        def search(rule, text, count):
            body = dict(RuleID=rule["ID"], RuleVersion=rule["Version"], ContainerID=container,
                        From=before.isoformat(), Until=datetime.now(timezone.utc).isoformat(),
                        Search=text, Limit=100)
            for _ in range(15):
                page = request("POST", archive, body, admin)
                if page["Matched"] >= count:
                    break
                time.sleep(1)
            assert page["Matched"] == count and not page["Partial"] and not page["Truncated"], page
            return [row["Line"] for row in page["Entries"]]

        rows = search(structured, "hello world", 1)
        sample = dict(SourceID=source, ContainerID=container, Parser="text", Stream="both")
        preview = request("POST", maps + "/sample" + env, sample, admin)["Samples"][0]
        assert preview["Parser"] == "text" and preview["Fields"]["message"] == line
        assert {key: preview["Fields"]["app." + key] for key in expected} == expected == json.loads(rows[0])

        # Remove only enclosing quotes, preserving the quotes around note's value.
        lines = sorted([line, "checkout wrapped", '"checkout unfinished'])
        assert sorted(search(raw, "CHECKOUT", len(lines))) == lines
        path = (f"/exports/env-{endpoint}/host-{plain['ID']}/container-{container}/plain/"
                f"rule-{raw['ID']}/v{raw['Version']}")
        files = cli("exec", vector, "find", path, "-type", "f").splitlines()
        assert files and all(name.endswith(".log") for name in files), files
        assert sorted(cli("exec", vector, "cat", *files).splitlines()) == lines
        for rule in [structured, raw]:
            update("stop", SourceID=source, ID=rule["ID"])

    if not __debug__ or cli("info", "-f", "{{.ID}}") != host:
        raise RuntimeError("Use Python assertions and the Agent's Docker daemon")
    if cli("ps", "-aq", "--filter", "name=^/portainer-vector$"):
        raise RuntimeError("Use a disposable host without a managed Vector")
    image = os.getenv("PORTAINER_TEST_VECTOR_IMAGE", "timberio/vector:0.63.0-alpine")
    cli("image", "inspect", image, "-f", "{{.Id}}")
    container = new_source()
    collector = None
    try:
        params = urllib.parse.urlencode(dict(action="install", hostId=host, image=image))
        collector = request("POST", maps + "/collector" + env + "&" + params, token=admin)
        assert collector["Running"] and collector["SyncState"] == "Synced"
        destination = update("destination", Name="History", Kind="Host")["Destinations"][-1]
        source = "container/" + container
        fields = [
            dict(Source=key, Name=alias, Type="timestamp" if key == "timestamp" else "string",
                 Enabled=True)
            for key, alias in [("timestamp", "at"), ("stream", "fd"), ("message", "text"),
                               ("container_id", "replica")]
        ]
        definition = dict(Path="review", DestinationID=destination["ID"], Parser="text",
                          TemplateID="container-archive", Stream="both",
                          Format=dict(Codec="JSONL", Separator=",", Fields=fields))
        rule = update("save", SourceID=source, Definition=definition)["Rules"][-1]
        update("start", SourceID=source, ID=rule["ID"])
        # Ensure Vector has had time to attach to this source.
        time.sleep(2)
        before = datetime.now(timezone.utc) - timedelta(seconds=2)
        for line, fd in [("first", 1), ("Second", 2), ("third", 1)]:
            cli("exec", container, "sh", "-c", 'echo "$1" > /proc/1/fd/"$2"', "sh", line, str(fd))
            time.sleep(0.1)
        body = dict(RuleID=rule["ID"], RuleVersion=rule["Version"], Service="", ContainerID=container,
                    From=before.isoformat(), Until=datetime.now(timezone.utc).isoformat(), Limit=100)
        request("POST", archive, body, operator, expected=403)

        def query(**overrides):
            return request("POST", archive, {**body, **overrides}, admin)

        for _ in range(15):
            page = query()
            if page["Matched"] == 3:
                break
            time.sleep(1)
        assert page["Matched"] == 3 and page["Files"] > 0
        assert not page["Partial"] and not page["Truncated"]
        entries = page["Entries"]
        assert [json.loads(row["Line"])["text"] for row in entries] == ["third", "Second", "first"]
        assert [row["Message"] for row in entries] == ["third", "Second", "first"]
        assert all(row["ContainerID"] == container for row in entries)
        assert [row["Stream"] for row in entries] == ["stdout", "stderr", "stdout"]
        update("stop", SourceID=source, ID=rule["ID"])
        # Changing both path and schema must leave v1 independently readable.
        definition["Path"] = "review-v2"
        definition["Format"]["Fields"] = [fields[2]]
        update("save", SourceID=source, ID=rule["ID"], Definition=definition)
        cli("rm", "-f", container)
        container = None
        row = request("GET", maps + env, token=admin)["Items"][0]
        assert row["ID"] == rule["ID"]
        current, previous = row["ArchiveVersions"]
        assert current["Version"] == 2 and not current["Fields"]["Time"]
        assert previous["Version"] == 1 and previous["Fields"]["Time"]
        assert not query(RuleVersion=2)["Entries"]
        # No live Docker logs exist now. The interval starts at the middle
        # record and ends immediately before the last record.
        assert query(From=entries[1]["Timestamp"], Until=entries[0]["Timestamp"])["Entries"] == entries[1:2]
        assert query(Stream="stderr", Search="seCONd")["Entries"] == entries[1:2]
        assert not query(Search="never-present")["Entries"]
        assert not query(ContainerID="0" * 64)["Entries"]
        # A whole UTC day uses Docker's directory archive, not a direct file.
        day = before.replace(hour=0, minute=0, second=0, microsecond=0)
        assert query(From=day.isoformat(), Until=(day + timedelta(days=2)).isoformat())["Entries"] == entries
        page = query(Limit=1)
        assert page["Matched"] == 3 and page["Truncated"] and page["Entries"] == entries[:1]
        if os.getenv("TEST_AGENT_RAW_TEXT") == "1":
            container = new_source()
            check_raw_text(container, destination["ID"], collector["ContainerID"])
        # A background collector reconciliation can briefly hold a helper.
        for _ in range(20):
            if not cli("ps", "-aq", "--filter", "label=io.portainer.log-export.helper=true"):
                break
            time.sleep(0.5)
        else:
            raise AssertionError("Archive reader leaked a helper")
    finally:
        if container:
            cli("rm", "-f", container)
        if collector:
            cli("rm", "-f", collector["ContainerID"])
            volume = collector["Volume"]
            cli("volume", "rm", volume, volume + "-config", volume + "-data")
