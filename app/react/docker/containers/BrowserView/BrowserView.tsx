import { useCurrentStateAndParams } from '@uirouter/react';
import { Monitor, Play } from 'lucide-react';
import { useCallback, useState } from 'react';

import { trimContainerName } from '@/docker/filters/utils';
import { useEnvironmentId } from '@/react/hooks/useEnvironmentId';
import { useIsPureAdmin } from '@/react/hooks/useUser';
import { useEnvironment } from '@/react/portainer/environments/queries';
import { useSystemStatus } from '@/react/portainer/system/useSystemStatus';

import { Alert } from '@@/Alert';
import { Badge } from '@@/Badge';
import { Button } from '@@/buttons';
import { Link } from '@@/Link';
import { PageHeader } from '@@/PageHeader';
import { Widget } from '@@/Widget';
import { FormError } from '@@/form-components/FormError';
import { Input, Select } from '@@/form-components/Input';

import { useContainer } from '../queries/useContainer';

import { Screen } from './Screen';
import {
  browserSocketUrl,
  containerPorts,
  supportsBrowser,
  validPath,
} from './target';

export function BrowserView() {
  const isAdmin = useIsPureAdmin();
  const status = useSystemStatus({ enabled: isAdmin });
  if (!isAdmin) {
    return (
      <Alert color="error">
        Only Portainer administrators can open a remote browser.
      </Alert>
    );
  }
  if (status.isLoading) {
    return <Widget.Loading />;
  }
  if (status.isError) {
    return (
      <Alert color="error">Unable to check remote browser availability.</Alert>
    );
  }
  if (!status.data?.RemoteBrowserEnabled) {
    return (
      <Alert color="info">
        Remote browser is disabled. Pull <code>jlesage/firefox-esr</code> on the
        Docker host, then select it in{' '}
        <Link
          to="portainer.settings"
          params={{ '#': 'remote-browser' }}
          data-cy="browser-settings"
        >
          Settings
        </Link>
        .
      </Alert>
    );
  }
  return <BrowserTarget />;
}

function BrowserTarget() {
  const environmentId = useEnvironmentId();
  const {
    params: { id, nodeName },
  } = useCurrentStateAndParams();
  const environment = useEnvironment(environmentId);
  const container = useContainer(
    { environmentId, containerId: id, nodeName },
    { select: (data) => data }
  );
  if (environment.isLoading || container.isLoading) {
    return <Widget.Loading />;
  }
  if (!environment.data || !container.data?.Id) {
    return <Alert color="error">Unable to load container details.</Alert>;
  }
  const containerId = container.data.Id;
  return (
    <>
      <PageHeader
        title="Remote browser"
        breadcrumbs={[
          { label: 'Containers', link: 'docker.containers' },
          {
            label:
              trimContainerName(container.data.Name) ||
              containerId.slice(0, 12),
            link: 'docker.containers.container',
            linkParams: { id: containerId, nodeName },
          },
          'Browser',
        ]}
      />
      <div className="mx-4 mb-4">
        {supportsBrowser(environment.data, container.data) ? (
          <BrowserSession
            key={`${environmentId}/${containerId}`}
            environmentId={environmentId}
            containerId={containerId}
            ports={containerPorts(container.data)}
          />
        ) : (
          <Alert color="info">
            Select a running application container with its own network
            namespace on a standalone Linux Docker host connected locally or
            through an Agent.
          </Alert>
        )}
      </div>
    </>
  );
}

function BrowserSession({
  environmentId,
  containerId,
  ports,
}: {
  environmentId: number;
  containerId: string;
  ports: number[];
}) {
  const [port, setPort] = useState(String(ports[0] || 80));
  const [protocol, setProtocol] = useState(port === '443' ? 'https' : 'http');
  const [path, setPath] = useState('/');
  const [socketUrl, setSocketUrl] = useState('');
  const [error, setError] = useState('');
  const endSession = useCallback((message = '') => {
    setSocketUrl('');
    setError(message);
  }, []);

  if (socketUrl) {
    return (
      <Screen
        url={socketUrl}
        address={`${protocol}://127.0.0.1:${port}${path}`}
        onEnd={endSession}
      />
    );
  }

  const portValid = /^[1-9]\d{0,4}$/.test(port) && Number(port) <= 65535;
  const pathValid = validPath(path);

  return (
    <Widget>
      <Widget.Title title="Firefox ESR" icon={Monitor}>
        <Badge type="info">Preview</Badge>
      </Widget.Title>
      <Widget.Body>
        <form
          className="space-y-4"
          onSubmit={(event) => {
            event.preventDefault();
            if (!portValid || !pathValid) {
              return;
            }
            try {
              setSocketUrl(
                browserSocketUrl(
                  environmentId,
                  containerId,
                  protocol,
                  port,
                  path
                )
              );
            } catch {
              setError('Unable to open a same-origin browser connection.');
            }
          }}
        >
          <p>
            Open a temporary browser on this container’s network. Firefox can
            reach other ports and services on that network. Only open trusted
            applications.
          </p>
          <div className="flex flex-wrap items-end gap-3">
            <div>
              <label htmlFor="browser-protocol">Protocol</label>
              <Select
                id="browser-protocol"
                data-cy="browser-protocol"
                options={[
                  { value: 'http', label: 'HTTP' },
                  { value: 'https', label: 'HTTPS' },
                ]}
                value={protocol}
                onChange={(e) => setProtocol(e.target.value)}
              />
            </div>
            <div>
              <label htmlFor="browser-host">Host</label>
              <Input
                id="browser-host"
                data-cy="browser-host"
                value="127.0.0.1"
                readOnly
              />
            </div>
            <div>
              <label htmlFor="browser-port">Container port</label>
              <Input
                id="browser-port"
                data-cy="browser-port"
                inputMode="numeric"
                list="browser-ports"
                value={port}
                onChange={(e) => setPort(e.target.value)}
                aria-invalid={!portValid}
                placeholder="8080"
              />
              <datalist id="browser-ports">
                {ports.map((p) => (
                  <option key={p} value={p} />
                ))}
              </datalist>
            </div>
            <div className="min-w-[12rem] flex-1">
              <label htmlFor="browser-path">Start path</label>
              <Input
                id="browser-path"
                data-cy="browser-path"
                value={path}
                onChange={(e) => setPath(e.target.value)}
                aria-invalid={!pathValid}
                placeholder="/"
                maxLength={512}
              />
            </div>
          </div>
          {!portValid && (
            <FormError>Enter a port between 1 and 65535.</FormError>
          )}
          {!pathValid && (
            <FormError>
              Start with a single slash. Use letters, digits, slash, dot,
              underscore, hyphen or tilde. Omit queries and fragments.
            </FormError>
          )}
          {error && <Alert color="error">{error}</Alert>}
          <div className="flex flex-wrap items-center gap-3">
            <Button
              type="submit"
              icon={Play}
              disabled={!portValid || !pathValid}
              data-cy="browser-start"
            >
              Start browser session
            </Button>
            <span className="text-muted text-sm">
              One session per user and per host. Sessions end when you
              disconnect, leave this page or reach the timeout set in{' '}
              <Link
                to="portainer.settings"
                params={{ '#': 'browser-worker' }}
                data-cy="browser-worker-settings"
              >
                Browser Worker
              </Link>
              .
            </span>
          </div>
        </form>
      </Widget.Body>
    </Widget>
  );
}
