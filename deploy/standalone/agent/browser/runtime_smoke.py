"""Run from a Linux Docker host with the PoC image and python:3.13-alpine cached.

python3 -B deploy/standalone/agent/browser/runtime_smoke.py IMAGE
This tests the isolated runtime only. It never joins an existing workload or
mounts the Docker socket. Use tests/browser_session.py for the Server path.
"""

import argparse
from contextlib import ExitStack
import os
from pathlib import Path
import select
import subprocess
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / 'tests'))
import browser_session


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
    image = parser.parse_args().image
    if docker('image', 'inspect', '--format',
              '{{index .Config.Labels "io.portainer.browser.runtime"}}', image) != 'firefox-esr-v1':
        parser.error('Build the browser-agent target first')

    with ExitStack() as cleanup:
        def start(*args):
            container = docker('create', '--pull=never', '--init', '--read-only',
                               '--cap-drop=ALL', '--security-opt=no-new-privileges',
                               '--user=10001:10001', *args)
            cleanup.callback(docker, 'rm', '-f', container)
            docker('start', container)
            return container

        fixture = Path(browser_session.__file__).read_text()
        target = start('--network=none', 'python:3.13-alpine', 'python', '-B', '-c', fixture, '--serve')
        # Only this offline fixture runs without limits on cgroup-less test hosts.
        limits = ['--cpus=0.5', '--memory=768m', '--memory-swap=768m', '--pids-limit=512']
        if docker('info', '--format', '{{.CgroupDriver}}') == 'none':
            print('Docker cgroups unavailable, resource enforcement was not tested.')
            limits = []
        worker = start(*limits, '--network=container:' + target, '--shm-size=128m',
                       '--tmpfs=/tmp:size=128m,nosuid,nodev,noexec,mode=1777',
                       '--entrypoint=/app/browser', image, 'http://127.0.0.1:8080/', '45')
        with subprocess.Popen(['docker', 'exec', '-i', worker, '/app/browser-bridge'],
                              stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
            browser_session.exercise(ExecBridge(proc), target)
        docker('exec', worker, 'sh', '-eu', '-c', """
            test "$(stat -c %a /tmp/browser/rfb.sock)" = 600
            awk '$4 == "0A" && $2 != "0100007F:1F90" { exit 1 }' /proc/net/tcp /proc/net/tcp6
            ! grep -Eq '@/tmp/.X11-unix|@.*rfb' /proc/net/unix
        """)
        if docker('wait', worker) != '124':
            raise RuntimeError('Expected the internal timeout to end the worker')
        print('PASS: private sockets only, worker expired without an Agent connection')


if __name__ == '__main__':
    main()
