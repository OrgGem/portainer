"""Test audit upgrade / rollback with two local binaries and a disposable data directory."""

import argparse
import contextlib
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
import time
import urllib.error
import urllib.request


AUDIT = "useractivity/audit/"


@contextlib.contextmanager
def server(binary, assets, directory):
    with contextlib.ExitStack() as stack:
        ports = []
        for _ in range(3):
            sock = stack.enter_context(socket.socket())
            sock.bind(("127.0.0.1", 0))
            ports.append(str(sock.getsockname()[1]))
    address = "127.0.0.1:" + ports[0]
    args = [
        binary, "--http-enabled", "--bind", address,
        "--bind-https", "127.0.0.1:" + ports[1],
        "--tunnel-addr", "127.0.0.1", "--tunnel-port", ports[2],
        "--data", directory / "data", "--assets", assets,
        "--templates", "http://127.0.0.1:1/templates.json",
        "--admin-password-file", directory / "password",
    ]
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    headers = {"Content-Type": "application/json"}

    def api(path, method="GET", payload=None):
        req = urllib.request.Request(
            "http://" + address + "/api/" + path,
            data=json.dumps(payload).encode() if payload is not None else None,
            headers=headers, method=method,
        )
        with opener.open(req, timeout=5) as response:
            body = response.read()
            if ".csv" in path:
                return body
            return json.loads(body or b"null")

    # The test never passes a Docker endpoint, the caller's secrets or a live database.
    with open(directory / "server.log", "wb") as log:
        proc = subprocess.Popen(
            args, cwd=directory, stdout=log, stderr=subprocess.STDOUT,
            env={"PATH": os.defpath, "GOMAXPROCS": "2", "HOME": str(directory)},
        )
        try:
            for _ in range(150):
                if proc.poll() is not None:
                    raise RuntimeError(f"{binary} exited during startup")
                try:
                    api("status")
                    break
                except urllib.error.URLError:
                    time.sleep(0.1)
            else:
                raise TimeoutError(f"{binary} did not respond")
            session = api("auth", "POST", {
                "Username": "admin", "Password": (directory / "password").read_text()
            })
            headers["Authorization"] = "Bearer " + session["jwt"]
            yield api
        finally:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()


def check_legacy(api):
    for source in ("useractivity/authlogs", "useractivity/logs"):
        assert "logs" in api(source)
        assert api(source + ".csv")


def exercise(previous, current, assets, directory):
    (directory / "data").mkdir()
    (directory / "password").write_text(secrets.token_urlsafe(28) + "9!Q")
    with server(previous, assets, directory) as api:
        api("teams", "POST", {"Name": "before"})
        check_legacy(api)
    with server(current, assets, directory) as api:
        assert api("teams")[0]["Name"] == "before"
        check_legacy(api)
        policy = api(AUDIT + "settings")
        assert not policy["enabled"] and not policy["destinations"]
        api(AUDIT + "settings", "PUT", dict(policy, enabled=True))
        api("teams", "POST", {"Name": "after"})
        for _ in range(50):
            rows = api(AUDIT + "events?action=team.create")["items"]
            if rows:
                break
            time.sleep(0.1)
        assert len(rows) == 1 and rows[0]["actor"]["type"] == "user"
        event_id = rows[0]["id"]
    with server(previous, assets, directory) as api:
        assert len(api("teams")) == 2
        api("teams", "POST", {"Name": "rollback"})
        check_legacy(api)
    with server(current, assets, directory) as api:
        assert len(api("teams")) == 3 and api(AUDIT + "settings")["enabled"]
        assert api(AUDIT + "events/" + event_id)["id"] == event_id
        check_legacy(api)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--previous", type=Path, required=True)
    parser.add_argument("--current", type=Path, required=True)
    parser.add_argument("--assets", type=Path, required=True)
    args = parser.parse_args()
    if args.previous.samefile(args.current):
        parser.error("Select distinct pre-audit and current server binaries")
    with tempfile.TemporaryDirectory() as root:
        exercise(args.previous.resolve(), args.current.resolve(), args.assets.resolve(), Path(root))
    print("PASS upgrade, rollback, re-upgrade, legacy routes and audit persistence")
