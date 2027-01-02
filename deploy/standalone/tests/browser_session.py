"""Firefox sidecar smoke test. Client needs websockets >=15 and the local Docker CLI.

Copy this script into a disposable python:3.13-alpine target and run it there
with --serve. It listens on loopback only. Do not publish the fixture port.
Run the client on the Docker host with PORTAINER_COOKIE set to the Cookie
header value and --ws-url pointing at the local Portainer browser WebSocket
(including endpointId, id, protocol=http and port=8080) and --target FULL_ID.
"""

import argparse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import os
import re
import struct
import subprocess
import time
from urllib.parse import parse_qs, urlsplit


PAGE = b"""<!doctype html><title>Firefox session test</title>
<style>
body{margin:0;background:#f2f6fa;color:#16253a;font:20px sans-serif;display:grid;
    place-items:center;height:100vh}
main{width:690px;background:white;border:1px solid #d4dfeb;border-radius:20px;
    box-shadow:0 14px 45px #203b5814;overflow:hidden}
section{padding:34px 42px}h1{font-size:32px;margin:16px 0 0}
small{color:#546881;letter-spacing:2px;font-weight:bold;font-size:15px}
#prompt{background:#2775c4;color:white;padding:28px 42px}
footer{display:flex;gap:80px;padding:28px 42px;border-bottom:1px solid #e6edf4}
strong{display:block;font-size:22px;margin-top:8px}
code{font-size:17px;color:#526983;display:block;padding:18px 42px}
</style>
<main>
<section><small>LOOPBACK TEST</small><h1 id="status">Check remote input</h1></section>
<div id="prompt">Click anywhere, then type poc21</div>
<footer>
<div><small>POINTER</small><strong id="pointer">Waiting</strong></div>
<div><small>KEYBOARD</small><strong id="keys">Waiting</strong></div>
</footer>
<code id="viewport"></code>
</main>
<script>
const show = (id, value) => document.getElementById(id).textContent = value;
show('viewport', location.origin + '  /  ' + innerWidth + ' x ' + innerHeight);
let clicked = false, text = '';
window.onclick = () => {
    clicked = true;
    text = '';
    show('pointer', 'Click received');
    show('keys', 'Waiting');
};
window.onkeydown = e => {
    if (!clicked || e.key.length !== 1) return;
    text = (text + e.key).slice(-5);
    show('keys', text);
    if (text === 'poc21') {
        show('status', 'Pointer and keyboard OK');
        show('prompt', 'Both events reached this container.');
        document.getElementById('prompt').style.background = '#107b60';
        fetch('/passed', {method: 'POST'});
    }
};
</script>"""


class Fixture(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == '/':
            self.server.passed = False
            body = PAGE
        elif self.path == '/result':
            body = b'passed' if self.server.passed else b'waiting'
        else:
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header('Content-Type', 'text/html' if self.path == '/' else 'text/plain')
        self.send_header('Cache-Control', 'no-store')
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        if self.path != '/passed':
            self.send_error(404)
            return
        self.server.passed = True
        self.send_response(204)
        self.end_headers()


def exercise(ws, target, expected_resolution=None):
    # RFB data can span several WS frames or arrive with multiple records in one.
    buf = bytearray()
    deadline = time.monotonic() + 100

    def read(n):
        while len(buf) < n:
            frame = ws.recv(timeout=max(0, deadline - time.monotonic()))
            if not isinstance(frame, bytes):
                raise ValueError('Expected binary WebSocket stream')
            buf.extend(frame)
        result = buf[:n]
        del buf[:n]
        return result

    version = b'RFB 003.008\n'
    if read(12) != version:
        raise ValueError('Expected RFB 3.8')
    ws.send(version)
    if 1 not in read(read(1)[0]):
        raise ValueError('Local bridge must offer RFB None security')
    ws.send(b'\x01')
    if read(4) != bytes(4):
        raise ValueError('RFB security negotiation failed')
    ws.send(b'\x01')
    width, height, size = struct.unpack('!HH16xI', read(24))
    if not (32 <= width <= 4096 and 32 <= height <= 4096 and size <= 4096):
        raise ValueError('Invalid RFB ServerInit')
    if expected_resolution and expected_resolution != f'{width}x{height}':
        raise ValueError(f'Expected {expected_resolution}, got {width}x{height}')
    read(size)
    print(f'RFB 3.8 connected at {width}x{height}', flush=True)
    ws.send(struct.pack('!B3x4B3H3B3x', 0, 32, 24, 0, 1, 255, 255, 255, 16, 8, 0))
    ws.send(struct.pack('!BxHi', 2, 1, 0))  # raw encoding
    x, y = width // 2, height // 2
    while time.monotonic() < deadline:
        # Request only the fixture's center. No screenshots or clipboard data.
        ws.send(struct.pack('!BBHHHH', 3, 0, x, y, 16, 16))
        if read(1)[0] != 0:
            raise ValueError('Expected framebuffer update')
        rendered = False
        for _ in range(struct.unpack('!xH', read(3))[0]):
            w, h, encoding = struct.unpack('!4xHHi', read(12))
            if encoding or w > width or h > height:
                raise ValueError('Unexpected RFB rectangle')
            rendered |= b'\xc4\x75\x27' in read(w * h * 4)
        if rendered:
            break
        time.sleep(0.2)
    else:
        raise TimeoutError('Fixture background never appeared in Firefox')

    for buttons in (1, 0):
        ws.send(struct.pack('!BBHH', 5, buttons, x, y))
    for char in 'poc21':
        for down in (1, 0):
            ws.send(struct.pack('!BB2xI', 4, down, ord(char)))
    probe = """import http.client
c = http.client.HTTPConnection('127.0.0.1', 8080, timeout=2)
c.request('GET', '/result')
print(c.getresponse().read().decode())"""
    for _ in range(10):
        time.sleep(0.3)
        result = subprocess.check_output(
            ['docker', 'exec', target, 'python', '-c', probe], timeout=15, text=True
        )
        if result.strip() == 'passed':
            print('PASS: Firefox rendered the loopback page and delivered pointer and keyboard events')
            return
    raise RuntimeError('Fixture did not confirm pointer and keyboard events')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--serve', action='store_true')
    parser.add_argument('--ws-url')
    parser.add_argument('--target')
    args = parser.parse_args()
    if args.serve:
        with ThreadingHTTPServer(('127.0.0.1', 8080), Fixture) as server:
            server.passed = False
            server.serve_forever()
        return

    from websockets.sync.client import connect

    url = urlsplit(args.ws_url or '')
    if (url.scheme not in ('ws', 'wss') or url.hostname not in ('127.0.0.1', '::1')
            or url.username is not None or not re.fullmatch('[0-9a-f]{64}', args.target or '')
            or parse_qs(url.query).get('id') != [args.target]):
        parser.error('Use a loopback --ws-url with id equal to --target (full container ID)')
    origin = ('https://' if url.scheme == 'wss' else 'http://') + url.netloc
    cookie = os.environ.get('PORTAINER_COOKIE')
    headers = {'Cookie': cookie} if cookie else {}
    with connect(args.ws_url, origin=origin, additional_headers=headers, proxy=None,
                 compression=None, open_timeout=45, close_timeout=5) as ws:
        exercise(ws, args.target)


if __name__ == '__main__':
    main()
