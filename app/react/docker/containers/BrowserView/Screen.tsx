import type RFB from '@novnc/novnc';
import clsx from 'clsx';
import { ClipboardPaste, Maximize2, Minimize2, Power } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { Badge } from '@@/Badge';
import { Button } from '@@/buttons';

import { loadViewer } from './loadViewer';
import { PasteForm } from './PasteForm';

// X11 keysyms of the Ctrl+V sent after the text reaches the remote clipboard.
const controlKey = 0xffe3;
const vKey = 0x0076;

export function Screen({
  url,
  address,
  onEnd,
}: {
  url: string;
  address: string;
  onEnd(message?: string): void;
}) {
  const viewport = useRef<HTMLDivElement>(null);
  const [connected, setConnected] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [pasting, setPasting] = useState(false);
  const viewer = useRef<RFB>();

  useEffect(() => {
    let disposed = false;
    let socket: WebSocket | undefined;
    let client: RFB | undefined;
    const timer = window.setTimeout(
      () => onEnd('The remote browser did not connect in time.'),
      90000
    );

    async function connect() {
      const { default: RemoteFramebuffer } = await loadViewer();
      if (disposed || !viewport.current) {
        return;
      }
      let reason = '';
      socket = new WebSocket(url);
      // Register before noVNC. Its disconnect event does not include the server's close reason.
      socket.addEventListener('close', (event) => {
        reason = event.reason;
      });
      client = new RemoteFramebuffer(viewport.current, socket, {
        shared: false,
      });
      viewer.current = client;
      client.scaleViewport = true;
      client.addEventListener('connect', () => {
        window.clearTimeout(timer);
        if (!disposed) {
          setConnected(true);
          client?.focus();
        }
      });
      client.addEventListener('disconnect', () => {
        if (!disposed) {
          onEnd(
            reason ||
              'The remote browser disconnected. Check the Firefox ESR image and the connection to Portainer.'
          );
        }
      });
    }

    connect().catch(() => {
      if (!disposed) {
        onEnd(
          'Unable to start the remote display. Open Portainer over HTTPS and try again.'
        );
      }
    });

    function close() {
      if (disposed) return;
      disposed = true;
      viewer.current = undefined;
      window.clearTimeout(timer);
      client?.disconnect();
      socket?.close();
    }
    function onPageHide() {
      close();
      onEnd();
    }
    window.addEventListener('pagehide', onPageHide);
    return () => {
      window.removeEventListener('pagehide', onPageHide);
      close();
    };
  }, [url, onEnd]);

  return (
    <div
      className={clsx(
        'flex flex-col overflow-hidden bg-gray-10 text-white',
        expanded ? 'fixed inset-0 z-50' : 'rounded-lg'
      )}
    >
      <div className="flex flex-wrap items-center gap-3 p-3">
        <Badge type={connected ? 'success' : 'info'}>
          {connected ? 'Connected' : 'Connecting'}
        </Badge>
        <span
          title={address}
          className="min-w-0 flex-1 truncate font-mono text-sm"
        >
          {address}
        </span>
        <Button
          color="default"
          icon={ClipboardPaste}
          data-cy="browser-paste"
          aria-expanded={pasting}
          onClick={() => setPasting((value) => !value)}
          disabled={!connected}
        >
          Paste text
        </Button>
        <Button
          color="default"
          icon={expanded ? Minimize2 : Maximize2}
          data-cy="browser-fullscreen"
          aria-expanded={expanded}
          aria-controls="browser-viewport"
          onClick={() => setExpanded((value) => !value)}
          disabled={!connected}
        >
          {expanded ? 'Restore' : 'Expand'}
        </Button>
        <Button
          color="danger"
          icon={Power}
          data-cy="browser-disconnect"
          onClick={() => onEnd()}
        >
          Disconnect
        </Button>
      </div>
      {pasting && <PasteForm onSubmit={paste} onCancel={closePaste} />}
      <div
        className="relative min-h-0 flex-1"
        style={
          expanded ? undefined : { flex: 'none', height: 'min(70vh, 56.25vw)' }
        }
      >
        <div
          id="browser-viewport"
          ref={viewport}
          className="absolute inset-0"
          data-cy="browser-viewport"
        />
        {!connected && (
          <div
            className="absolute inset-0 grid place-items-center bg-gray-10"
            role="status"
          >
            Starting Firefox ESR…
          </div>
        )}
      </div>
    </div>
  );

  // One way only: the remote display is set up to never send its clipboard.
  function paste(text: string) {
    const client = viewer.current;
    if (client) {
      client.clipboardPasteFrom(text);
      client.sendKey(controlKey, 'ControlLeft', true);
      client.sendKey(vKey, 'KeyV');
      client.sendKey(controlKey, 'ControlLeft', false);
    }
    closePaste();
  }

  function closePaste() {
    setPasting(false);
    viewer.current?.focus();
  }
}
