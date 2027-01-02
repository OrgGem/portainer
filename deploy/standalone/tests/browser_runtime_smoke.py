"""Run on Linux Docker with jlesage/firefox-esr and python:3.13-alpine cached.

python3 -B deploy/standalone/tests/browser_runtime_smoke.py IMAGE
This tests the isolated runtime only. It never joins an existing workload or
mounts the Docker socket. Use tests/browser_session.py for the Server path.
"""

import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import select
import subprocess
import time

import browser_session

RUNTIME = Path(__file__).resolve().parents[3] / 'api/http/handler/websocket/browser'
LIFETIME = 45


def docker(*args):
    return subprocess.check_output(['docker', *args], timeout=90, text=True).strip()


class ExecBridge:
    """Binary RFB on Docker exec stdin and stdout without a TTY."""

    def __init__(self, proc):
        self.proc = proc

    def recv(self, timeout):
        if not select.select([self.proc.stdout], [], [], timeout)[0]:
            raise TimeoutError('No RFB data')
        data = os.read(self.proc.stdout.fileno(), 4096)
        if not data:
            raise EOFError('Browser bridge closed')
        return data

    def send(self, frame):
        self.proc.stdin.write(frame)
        self.proc.stdin.flush()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('image')
    parser.add_argument('--resolution', default='1280x720',
                        choices=['1280x720', '1366x768', '1600x900', '1920x1080'])
    parser.add_argument('--fps', default=15, type=int, choices=range(1, 31))
    args = parser.parse_args()
    image = args.image
    info = json.loads(docker('image', 'inspect', '--', image))[0]
    config = info['Config']
    labels = config.get('Labels') or {}
    if (labels.get('org.label-schema.name') != 'firefox-esr' or
            labels.get('org.label-schema.vcs-url') != 'https://github.com/jlesage/docker-firefox-esr' or
            labels.get('io.portainer.browser.runtime') or labels.get('io.portainer.agent') == 'true' or
            set(config.get('Volumes') or {}) - {'/config'}):
        parser.error('Use a local jlesage/firefox-esr image without extra volumes')

    # Exercise the exact scripts embedded in the Server, without bind mounts.
    session = (RUNTIME / 'stock-session.sh').read_text()
    bridge = (RUNTIME / 'stock-bridge.sh').read_text()
    policies = (RUNTIME / 'policies.json').read_text()

    with ExitStack() as cleanup:
        def start(*args):
            container = docker('create', '--pull=never', '--init', '--read-only',
                               '--cap-drop=ALL', '--security-opt=no-new-privileges',
                               '--user=10001:10001', *args)
            cleanup.callback(docker, 'rm', '-f', '-v', container)
            docker('start', container)
            return container

        fixture = Path(browser_session.__file__).read_text()
        target = start('--network=none', 'python:3.13-alpine', 'python', '-B', '-c', fixture, '--serve')
        # Only this offline fixture runs without limits on cgroup-less test hosts.
        limits = ['--cpus=0.5', '--memory=768m', '--memory-swap=768m', '--pids-limit=512']
        if docker('info', '--format', '{{.CgroupDriver}}') == 'none':
            print('Docker cgroups unavailable, resource enforcement was not tested.')
            limits = []
        started = time.monotonic()
        worker = start(*limits, '--network=container:' + target, '--shm-size=128m',
                       '--cap-add=NET_BIND_SERVICE', '--log-driver=none',
                       '--tmpfs=/tmp:size=128m,nosuid,nodev,noexec,mode=1777',
                       '--tmpfs=/config:size=1m,nosuid,nodev,noexec',
                       '--tmpfs=/etc/firefox:size=64k,nosuid,nodev,noexec,mode=1777',
                       '--entrypoint=/usr/bin/timeout', info['Id'], '-k', '2', str(LIFETIME),
                       '/bin/sh', '-c', session, 'browser-session', 'http://127.0.0.1:8080/', policies,
                       args.resolution, str(args.fps))
        with subprocess.Popen(['docker', 'exec', '-i', worker, '/bin/sh', '-c', bridge],
                              stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
            try:
                browser_session.exercise(ExecBridge(proc), target, args.resolution)
            finally:
                # openssl s_client -quiet ignores stdin EOF. Disconnect the CLI
                # explicitly so we can inspect the worker before its deadline.
                if proc.poll() is None:
                    proc.kill()
        docker('exec', worker, 'sh', '-eu', '-c', """
            test "$(stat -c %a /tmp/browser/rfb.sock)" = 600
            test -S /tmp/browser/relay.sock
            test -S /tmp/.X11-unix/X21
            awk '$4 == "0A" && $2 != "0100007F:1F90" { exit 1 }' /proc/net/tcp /proc/net/tcp6
            ! grep -Eq '@/tmp/.X11-unix|@.*rfb' /proc/net/unix
        """)
        # Coreutils timeout reports 124, BusyBox propagates SIGTERM (143).
        code = docker('wait', worker)
        if code not in ('124', '143') or time.monotonic() - started < LIFETIME - 1:
            raise RuntimeError(f'Expected the internal timeout to end the worker, got {code}')
        print('PASS: private sockets only, worker expired after the viewer disconnected')


if __name__ == '__main__':
    main()
