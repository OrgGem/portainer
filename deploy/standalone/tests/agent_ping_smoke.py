"""Exercise Docker Agent entry permissions against a disposable Portainer server."""
import json
import os
import secrets
import subprocess
import time
import urllib.error
import urllib.request
import uuid


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True, timeout=120).strip()


def check_diagram_access(request, endpoint_id, owner, operator):
    """Verify sharing, revocation and stale writes on the disposable server."""
    credentials = {"Username": "diagram-editor", "Password": secrets.token_urlsafe(24)}
    request("POST", "/users", {**credentials, "Role": 1}, owner)
    editor = request("POST", "/auth", credentials)["jwt"]
    body = {
        "version": 1, "name": "Lab", "environmentIds": [endpoint_id],
        "devices": [], "links": [], "positions": {f"{endpoint_id}/host": {"x": 5, "y": 10}},
    }
    payload = {"body": body, "access": "private", "revision": 0}
    request("POST", "/network-maps", payload, operator, expected=403)
    created = request("POST", "/network-maps", payload, owner)
    path = "/network-maps/" + created["id"]
    assert request("GET", "/network-maps", token=editor) == []
    request("GET", path, token=editor, expected=404)

    payload.update(access="view", revision=1)
    view = request("PUT", path, payload, owner)
    assert request("GET", path, token=editor) == view
    request("GET", path, token=operator, expected=403)
    payload.update(revision=2)
    request("PUT", path, payload, editor, expected=403)

    payload.update(access="edit")
    request("PUT", path, payload, owner)
    payload.update(revision=3)
    body["name"] = "Edited"
    edited = request("PUT", path, payload, editor)
    assert edited["ownerId"] == created["ownerId"] and edited["revision"] == 4
    request("PUT", path, payload, owner, expected=409)
    request("DELETE", path + "?revision=4", token=editor, expected=403)

    payload.update(access="private", revision=4)
    request("PUT", path, payload, owner)
    request("GET", path, token=editor, expected=404)
    request("DELETE", path + "?revision=5", token=owner, expected=204)
    request("GET", path, token=owner, expected=404)


def main():
    project = "portainer-agent-ping-" + uuid.uuid4().hex[:10]
    network = project + "-net"
    data = project + "-data"
    server = project + "-server"
    agent = project + "-agent"
    monitor = os.environ.get("TEST_AGENT_METRICS")
    archive = os.environ.get("TEST_AGENT_ARCHIVE") == "1"
    elastic = os.environ.get("TEST_AGENT_ELASTIC") == "1"
    if archive and elastic:
        raise RuntimeError("Run the archive and Elasticsearch fixtures on separate disposable hosts")
    mount = os.environ.get("TEST_AGENT_SOCKET_VOLUME") if archive or elastic else None
    setup_token = secrets.token_hex(32)
    base = ""
    checks = []

    def request(method, path, payload=None, token=None, expected=200):
        headers = {"Content-Type": "application/json"}
        if path == "/users/admin/init":
            headers["X-Setup-Token"] = setup_token
        if token:
            headers["Authorization"] = "Bearer " + token
        body = None if payload is None else json.dumps(payload).encode()
        req = urllib.request.Request(base + "/api" + path, data=body, headers=headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=90) as response:
                status, content = response.status, response.read()
                if path.startswith("/stacks/log-mappings/archive?"):
                    assert response.headers["Cache-Control"] == "no-store"
        except urllib.error.HTTPError as error:
            status, content = error.code, error.read()
        assert status == expected, f"{method} {path}: expected {expected}, got {status}: {content[:300]!r}"
        if content[:1] in (b"{", b"["):
            return json.loads(content)
        return content

    def create_agent_endpoint(name, group_id, admin):
        fields = {
            "Name": name,
            "EndpointCreationType": "2",
            "URL": "tcp://" + agent + ":9001",
            "GroupID": str(group_id),
            "TLS": "true",
            "TLSSkipVerify": "true",
            "TLSSkipClientVerify": "true",
        }
        boundary = uuid.uuid4().hex
        body = "".join(
            f'--{boundary}\r\nContent-Disposition: form-data; name="{key}"\r\n\r\n{value}\r\n'
            for key, value in fields.items()
        ) + f"--{boundary}--\r\n"
        req = urllib.request.Request(
            base + "/api/endpoints",
            data=body.encode(),
            headers={
                "Authorization": "Bearer " + admin,
                "Content-Type": "multipart/form-data; boundary=" + boundary,
            },
            method="POST",
        )
        with urllib.request.urlopen(req, timeout=120) as response:
            return json.load(response)

    try:
        docker("network", "create", network)
        docker("volume", "create", data)
        docker(
            "run", "-d", "--name", agent, "--network", network,
            "-v", mount + ":/var/run" if mount else "/var/run/docker.sock:/var/run/docker.sock",
            *(["-v", "/:/host:ro", "-e", "PORTAINER_METRICS_HOST_ROOT=/host"] if monitor == "mounted" else []),
            os.environ.get("PORTAINER_TEST_AGENT_IMAGE", "portainer/agent:2.45.3"),
        )
        docker(
            "run", "-d", "--name", server, "--network", network,
            "-e", "NO_PROXY=localhost,127.0.0.1," + agent, "-e", "no_proxy=localhost,127.0.0.1," + agent,
            "-p", "127.0.0.1::9000", "-v", data + ":/data",
            *(["-e", "PORTAINER_VECTOR_HOT_RELOAD=1,2"] if archive or elastic else []),
            os.environ["PORTAINER_TEST_IMAGE"],
            "--http-enabled", "--setup-token", setup_token,
        )
        base = "http://" + docker("port", server, "9000/tcp")
        for _ in range(90):
            try:
                request("GET", "/status")
                break
            except (OSError, AssertionError):
                time.sleep(1)
        else:
            raise AssertionError("Portainer did not become ready")

        password = secrets.token_urlsafe(24)
        request("POST", "/users/admin/init", {"Username": "admin", "Password": password})
        admin = request("POST", "/auth", {"Username": "admin", "Password": password})["jwt"]

        for access_source in ("direct", "team"):
            user_name = project + "-" + access_source
            user = request("POST", "/users", {"Username": user_name, "Password": password, "Role": 2}, admin)
            token = request("POST", "/auth", {"Username": user_name, "Password": password})["jwt"]
            group = request("POST", "/endpoint_groups", {"Name": project + "-" + access_source}, admin)
            endpoint = create_agent_endpoint(project + "-" + access_source, group["Id"], admin)
            policy = {"RoleId": 5, "StandaloneRole": "operator"}

            if access_source == "direct":
                request("PUT", f"/endpoints/{endpoint['Id']}", {
                    "UserAccessPolicies": {str(user["Id"]): policy},
                }, admin)
            else:
                team = request("POST", "/teams", {"Name": project + "-operators"}, admin)
                request("POST", "/team_memberships", {
                    "UserID": user["Id"], "TeamID": team["Id"], "Role": 2,
                }, admin)
                request("PUT", f"/endpoint_groups/{group['Id']}", {
                    "TeamAccessPolicies": {str(team["Id"]): policy},
                }, admin)

            request("GET", f"/endpoints/{endpoint['Id']}?excludeSnapshot=true", token=token)
            request("GET", f"/endpoints/{endpoint['Id']}/docker/_ping", token=token)
            version = request("GET", f"/endpoints/{endpoint['Id']}/docker/version", token=token)
            info = request("GET", f"/endpoints/{endpoint['Id']}/docker/info", token=token)
            request("GET", f"/endpoints/{endpoint['Id']}/docker/ping", token=token, expected=204)
            request("GET", f"/docker/{endpoint['Id']}/dashboard", token=token)
            if os.environ.get("TEST_AGENT_TOPOLOGY"):
                path = f"/endpoints/{endpoint['Id']}/topology"
                request("GET", path, token=token, expected=403)
                layers = request("GET", path, token=admin)
                assert layers["EndpointID"] == endpoint["Id"] and not layers["Unavailable"]
                assert not layers["Stacks"] and not layers["Traffic"]["Routes"] and not layers["Logs"]["Rules"]
                stacks = request("GET", path + "?layers=stacks", token=admin)
                assert "Stacks" in stacks and "Logs" not in stacks and "Traffic" not in stacks
                checks.append(f"{access_source} Agent topology restricted to admins and requested layers")
                if access_source == "direct":
                    check_diagram_access(request, endpoint["Id"], admin, token)
                    checks.append("Diagram sharing, operator restrictions, revocation and stale writes")
            if archive and access_source == "direct":
                from log_archive_smoke import check_archive

                check_archive(request, endpoint["Id"], admin, token, info["ID"])
                checks.append("Agent Host archive time, text, stream, source removal, limit and access")
                if os.environ.get("TEST_AGENT_RAW_TEXT") == "1":
                    checks.append("Raw text preview, extracted JSONL fields, .log file contents and archive search")
            if elastic and access_source == "direct":
                from log_elastic_smoke import check_elasticsearch

                check_elasticsearch(request, endpoint["Id"], admin, token, info["ID"])
                checks.append("Managed Vector Elasticsearch TLS, API key, typed mapping, source filter and removal")
            if monitor:
                sample = request("GET", f"/endpoints/{endpoint['Id']}/metrics", token=token)
                if monitor == "mounted":
                    assert sample["source"].endswith("Portainer Agent"), sample
                    assert sample["cpu"]["used"] is not None and sample["memory"]["used"] > 0 and sample["mounts"], sample
                    assert sample["cpu"]["total"] == info["NCPU"]
                else:
                    assert sample["cpu"]["used"] is None and sample["memory"]["used"] is None, sample
                loads = request("GET", f"/endpoints/{endpoint['Id']}/monitoring/metrics?view=workloads", token=token)
                assert "containers" in loads
                checks.append(f"{access_source} Agent metrics ({monitor}) and workloads")
            assert version.get("ApiVersion"), version
            assert info.get("ID"), info
            checks.append(f"{access_source} Operator opened Agent environment, version/info/ping/dashboard succeeded")

        print(json.dumps({"passed": checks, "agent": os.environ.get("PORTAINER_TEST_AGENT_IMAGE", "portainer/agent:2.45.3")}, indent=2))
    finally:
        for container in (server, agent):
            subprocess.run(["docker", "rm", "-f", container], capture_output=True, timeout=60)
        subprocess.run(["docker", "volume", "rm", data], capture_output=True, timeout=60)
        subprocess.run(["docker", "network", "rm", network], capture_output=True, timeout=60)


if __name__ == "__main__":
    main()
