import { useState, useEffect, useRef, useCallback } from 'react';
import { useCurrentStateAndParams } from '@uirouter/react';
import { useQuery } from '@tanstack/react-query';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';
import {
  ContainerSettings,
  type ContainerOptions,
  SettingsSummary,
  settingsError,
} from '@/react/portainer/managed-containers/ContainerSettings';
import { useIsPureAdmin } from '@/react/hooks/useUser';

import { PageHeader } from '@@/PageHeader';
import { Link } from '@@/Link';

import { RoutePolicy } from './RoutePolicy';
import {
  ProxyMatrix,
  type BackendHealth,
  type ProxyRoute,
} from './ProxyMatrix';
import styles from './Traffic.module.css';

type Gateway = {
  Runtime?: ContainerOptions;
  NetworkMode?: 'bridge' | 'host' | '';
  DNSServers?: string;
  Address: string;
  Port: number;
  HTTPSPort: number;
  ProxyImage: string;
  APIImage: string;
};
export type Certificate = {
  ID: string;
  Name: string;
  Names: string[];
  Expires: number;
  Expired: boolean;
  Expiring: boolean;
};
export type Route = {
  Certificate?: string;
  Header?: string;
  HeaderValue?: string;
  Canary?: string;
  CanaryPort?: number;
  CanaryPercent?: number;
  Redirect?: boolean;
  AccessLog?: boolean;
  Maintenance?: boolean;
  Source: string;
  Host: string;
  Path: string;
  Port: number;
  Limit: number;
  Window: number;
  Timeout: number;
  Balance: string;
  Check: string;
  Methods: string;
  Allow: string;
  Deny: string;
  Disabled: boolean;
};
type Revision = {
  Number: number;
  Routes: Route[] | null;
  Proxies?: ProxyRoute[] | null;
  Actor: number;
  Created: number;
  Hash?: string;
  Deployments?: Record<string, string>;
  ProposalID?: string;
};
export type Source = {
  Commit?: string;
  ID: string;
  Stack: string;
  StackID: number;
  Service: string;
  Ready: boolean;
  Network: string;
  Alias: string;
  Compose: string;
  Published: boolean;
  Replicas: number;
};
type Status = {
  Certificates?: Certificate[];
  Proposals?: {
    ID: string;
    Author: number;
    StackID: number;
    Route: Route;
    Commit: string;
    Base: number;
  }[];
  Audit?: {
    At: number;
    Actor: number;
    Action: string;
    Operation: string;
    Result: string;
    Revision: number;
  }[];
  Candidate?: Revision;
  CanaryHealth?: Record<string, BackendHealth>;
  ProxyHealth?: Record<string, BackendHealth> | null;
  HostID: string;
  Generation: number;
  Status: string;
  Problem: string;
  Forgettable?: boolean;
  Running: boolean;
  Version: number;
  Reload: string;
  Pair: Gateway & {
    Token: string;
    Proxy: string;
    Exportable?: boolean;
    ProxyID: string;
    APIID: string;
  };
  Applied: Revision;
  History: Revision[] | null;
  Draft: Route[] | null;
  DraftProxies?: ProxyRoute[] | null;
  Pending: Revision | null;
  Sources: Source[] | null;
  Health: Record<string, BackendHealth> | null;
  Preview: string;
  Images: string[] | null;
};
type Env = { Id: number; Name: string; Type: number; URL?: string };
const defaults: Gateway = {
  NetworkMode: 'bridge',
  DNSServers: '',
  Address: '',
  HTTPSPort: 0,
  Port: 8080,
  APIImage: '',
  ProxyImage: '',
};
const empty: Route = {
  Source: '',
  Host: '',
  Path: '/',
  Port: 8080,
  Limit: 0,
  Window: 10,
  Timeout: 30,
  Balance: 'roundrobin',
  Check: '',
  Methods: '',
  Allow: '',
  Deny: '',
  Disabled: false,
};
function gatewayFromPair(pair: Status['Pair']): Gateway {
  return {
    Runtime: pair.Runtime,
    NetworkMode: pair.NetworkMode === 'host' ? 'host' : 'bridge',
    DNSServers: pair.DNSServers || '',
    Address: pair.Address || '',
    HTTPSPort: pair.HTTPSPort || 0,
    Port: pair.Port || 8080,
    APIImage: pair.APIImage || '',
    ProxyImage: pair.ProxyImage || '',
  };
}

function normalizeProxyForDiff(p: ProxyRoute) {
  return {
    ID: p.ID || '',
    Name: p.Name || '',
    Kind: p.Kind,
    ListenAddress: p.ListenAddress || '',
    ListenPort: p.ListenPort || 0,
    Host: (p.Host || '').toLowerCase(),
    Path:
      p.Kind === 'http_shared' || p.Kind === 'http_dedicated'
        ? p.Path || '/'
        : '',
    Certificate: p.Certificate || '',
    Redirect: Boolean(p.Redirect),
    HostHeader: p.HostHeader || '',
    Balance: p.Balance || 'roundrobin',
    CheckPath: p.CheckPath || '',
    Timeout: p.Timeout || 30,
    ConnectTimeout: p.ConnectTimeout || 5,
    Methods: p.Methods || '',
    Allow: p.Allow || '',
    Deny: p.Deny || '',
    Limit: p.Limit || 0,
    Window: p.Window || 10,
    AccessLog: Boolean(p.AccessLog),
    Disabled: Boolean(p.Disabled),
    Targets: (p.Targets || []).map((t) => ({
      Address: (t.Address || '').trim(),
      Port: t.Port || 0,
      Weight: t.Weight || 100,
      Backup: Boolean(t.Backup),
      Check: Boolean(t.Check),
      SSL: Boolean(t.SSL),
      Verify: t.SSL ? t.Verify || 'none' : '',
      SNI: t.SSL ? (t.SNI || '').toLowerCase() : '',
    })),
  };
}

function changes(
  beforeRoutes: Route[],
  afterRoutes: Route[],
  beforeProxies: ProxyRoute[],
  afterProxies: ProxyRoute[]
) {
  const lines: string[] = [];
  const removedRoutes = beforeRoutes.filter(
    (r) => !afterRoutes.some((v) => JSON.stringify(v) === JSON.stringify(r))
  );
  const addedRoutes = afterRoutes.filter(
    (r) => !beforeRoutes.some((v) => JSON.stringify(v) === JSON.stringify(r))
  );
  for (const r of removedRoutes) lines.push('- route ' + JSON.stringify(r));
  for (const r of addedRoutes) lines.push('+ route ' + JSON.stringify(r));
  const normBefore = beforeProxies.map((p) =>
    JSON.stringify(normalizeProxyForDiff(p))
  );
  const normAfter = afterProxies.map((p) =>
    JSON.stringify(normalizeProxyForDiff(p))
  );
  beforeProxies.forEach((p, i) => {
    if (!normAfter.includes(normBefore[i]))
      lines.push('- proxy ' + JSON.stringify(p));
  });
  afterProxies.forEach((p, i) => {
    if (!normBefore.includes(normAfter[i]))
      lines.push('+ proxy ' + JSON.stringify(p));
  });
  return lines.join('\n') || 'No changes';
}

function parseEnvId(raw: unknown) {
  const n = Number(raw);
  return Number.isInteger(n) && n > 0 ? n : 0;
}

export function TrafficView() {
  const admin = useIsPureAdmin();
  const { params } = useCurrentStateAndParams();
  const paramEnv = parseEnvId(params.environmentId);
  const [selected, setSelected] = useState<{ param: number; env: number }>({
    param: paramEnv,
    env: paramEnv,
  });
  const env = selected.param === paramEnv ? selected.env : paramEnv;
  function setEnv(next: number) {
    setSelected({ param: paramEnv, env: next });
  }
  const envs = useQuery({
    queryKey: ['traffic', 'targets'],
    queryFn: async () =>
      (
        await axios.get<Env[]>('endpoints', { params: { limit: 0 } })
      ).data.filter(
        (e) =>
          e.Type === 2 ||
          (e.Type === 1 && Boolean(e.URL?.startsWith('unix://')))
      ),
    enabled: admin,
  });
  if (!admin) return <p>Administrator access required.</p>;
  return (
    <>
      <PageHeader title="Traffic" breadcrumbs={['Traffic']} />
      <div className={styles.outer}>
        <label>
          Environment
          <select value={env} onChange={(e) => setEnv(Number(e.target.value))}>
            <option value={0}>Select Docker Local or Agent</option>
            {envs.data?.map((e) => (
              <option key={e.Id} value={e.Id}>
                {e.Name} · {e.Type === 2 ? 'Agent' : 'Local'}
              </option>
            ))}
          </select>
        </label>
        {envs.isError && <p role="alert">Unable to list environments.</p>}
        {env > 0 && <TrafficPanel key={env} id={env} />}
      </div>
    </>
  );
}
const paths: Record<string, string> = {
  draft: 'routes',
  preview: 'preview',
  apply: 'apply',
  rollback: 'rollback',
};
export function TrafficPanel({
  id,
  stackId,
}: {
  id: number;
  stackId?: number;
}) {
  const base = `endpoints/${id}/traffic`;
  const [data, setData] = useState<Status>();
  const [form, update] = useState(defaults);
  const [pull, setPull] = useState(false);
  const [routes, edit] = useState<Route[]>();
  const [proxies, editProxies] = useState<ProxyRoute[]>();
  const [proposal, setProposal] = useState('');
  const [pins, setPins] = useState<Record<string, string>>();
  const [preview, setPreview] = useState('');
  const [generation, setGen] = useState<number>();
  const [error, fail] = useState('');
  const [busy, setBusy] = useState(false);
  const [delay, changeDelay] = useState(30);
  const [checked, check] = useState<Status['Pair']>();
  const [message, notify] = useState('');
  const [maintenance, maintain] = useState(false);
  const [pending, ask] = useState<{
    action: string;
    revision?: number;
    proposalId?: string;
  }>();
  const last = useRef(0);
  const active = useRef(false);
  const refresh = useCallback(async () => {
    if (active.current) return;
    active.current = true;
    try {
      const v = (await axios.get<Status>(base + '/gateway')).data;
      setData(v);
      if (v.Pair.Token && !last.current) update(gatewayFromPair(v.Pair));
      fail('');
    } catch (err) {
      setData((prev) =>
        prev
          ? {
              ...prev,
              Status: 'Unknown',
              Health: null,
              ProxyHealth: null,
              CanaryHealth: undefined,
              Problem: 'Unable to refresh. Traffic may still be running.',
            }
          : prev
      );
      fail(parseAxiosError(err as Error).message);
    } finally {
      last.current = Date.now();
      active.current = false;
    }
  }, [base]);
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    let closed = false;
    async function poll() {
      clearTimeout(timer);
      if (closed || document.hidden) return;
      if (!last.current || (delay && Date.now() - last.current >= delay * 1000))
        await refresh();
      if (!closed && delay && !document.hidden)
        timer = setTimeout(
          poll,
          Math.max(1000, delay * 1000 - Date.now() + last.current)
        );
    }
    poll();
    document.addEventListener('visibilitychange', poll);
    return () => {
      closed = true;
      clearTimeout(timer);
      document.removeEventListener('visibilitychange', poll);
    };
  }, [refresh, delay]);
  const images = useQuery({
    queryKey: ['traffic', base, 'images'],
    enabled: Boolean(data && !stackId && (!data.Pair.Token || maintenance)),
    queryFn: async () =>
      (await axios.get<Status>(base + '/images')).data.Images || [],
    refetchOnWindowFocus: false,
    retry: false,
  });
  if (!data)
    return (
      <div role="status">
        {error || 'Loading gateway…'}
        {error && (
          <button type="button" onClick={refresh}>
            Retry
          </button>
        )}
      </div>
    );
  const current = data;
  const installed = !!data.Pair.Token;
  const hostMode = data.Pair.NetworkMode === 'host';
  const list = routes ?? data.Applied.Routes ?? [];
  const proxyList = proxies ?? data.Applied.Proxies ?? [];
  const hasEdits = routes !== undefined || proxies !== undefined;
  const hasSavedDraft = data.Draft != null || data.DraftProxies != null;
  const addressRequiresHost =
    installed &&
    (data.Pair.Address === '0.0.0.0' ||
      Boolean(data.Pair.Address?.startsWith('127.')));
  const maintenanceModeConflict = installed
    ? form.NetworkMode === 'host' &&
      (data.Applied.Routes || []).some((r) => !r.Disabled)
      ? 'Disable all active Compose routes before switching this gateway to Host network mode.'
      : form.NetworkMode !== 'host' &&
          (data.Applied.Proxies || []).some(
            (p) => !p.Disabled && p.Kind !== 'http_shared'
          )
        ? 'Disable all active TLS-SNI or dedicated HTTP/TCP proxy rules before switching to Bridge network mode.'
        : ''
    : '';
  const sources = data.Sources || [];
  const stale = generation !== undefined && generation !== data.Generation;
  const choices = sources.filter((s) => !stackId || s.StackID === stackId);
  function change(next: Route[]) {
    if (generation === undefined) setGen(current.Generation);
    edit(next);
    setPreview('');
    setPins(undefined);
    setProposal('');
    ask(undefined);
    notify('');
  }
  function changeProxies(next: ProxyRoute[]) {
    if (generation === undefined) setGen(current.Generation);
    editProxies(next);
    setPreview('');
    setPins(undefined);
    setProposal('');
    ask(undefined);
    notify('');
  }
  function reset() {
    edit(undefined);
    editProxies(undefined);
    setGen(undefined);
    setPreview('');
    setPins(undefined);
    setProposal('');
    ask(undefined);
  }
  async function run(action: string, revision?: number, proposalId?: string) {
    if (active.current) {
      notify('Refreshing gateway. Please retry shortly.');
      return;
    }
    if (stale && action !== 'preflight') {
      fail('Discard stale edits before making changes.');
      return;
    }
    setBusy(true);
    fail('');
    notify('');
    ask(undefined);
    if (action === 'preflight') check(undefined);
    active.current = true;
    try {
      const v = (
        await axios.request<Status>({
          url: base + '/' + (paths[action] || 'gateway/actions'),
          method: action === 'draft' ? 'PUT' : 'POST',
          timeout: 125000,
          data: {
            Action: action,
            HostID: current.HostID,
            Generation: generation ?? current.Generation,
            Gateway: ['preflight', 'install', 'change-images'].includes(action)
              ? {
                  ...form,
                  Runtime:
                    form.NetworkMode === 'host' && form.Runtime
                      ? {
                          ...form.Runtime,
                          Network: undefined,
                          NetworkID: undefined,
                        }
                      : form.Runtime,
                }
              : undefined,
            Verified: checked,
            Pull: action === 'preflight' && pull,
            Routes: list,
            Proxies: proxyList,
            Revision: revision,
            ProposalID:
              proposalId || (action === 'apply' ? proposal : undefined),
            Deployments: action === 'apply' ? pins : undefined,
          },
        })
      ).data;
      if (action === 'preview') {
        if (proposalId) {
          if (!v.Candidate?.Routes) throw Error('Missing proposed routes');
          edit(v.Candidate.Routes);
          editProxies(undefined);
          setGen(current.Generation);
          setProposal(proposalId);
        }
        setPins(v.Candidate?.Deployments);
        setPreview(v.Preview);
        return;
      }
      if (action === 'preflight') {
        check(v.Pair);
        setPull(false);
        notify('Image pair passed validation and reload.');
        return;
      }
      // The host may stay unreachable, so a refresh cannot replace the old view.
      if (action === 'forget') setData(v);
      reset();
      maintain(false);
      update(defaults);
      check(undefined);
      notify(
        action === 'draft'
          ? 'Draft saved. Active routes are unchanged.'
          : 'Operation completed.'
      );
    } catch (err) {
      const reason = parseAxiosError(err as Error).message;
      if (['preflight', 'install', 'change-images'].includes(action))
        check(undefined);
      if (action === 'apply') {
        if (proposal) reset();
        else {
          setPreview('');
          setPins(undefined);
        }
      }
      active.current = false;
      await refresh();
      fail(reason);
      return;
    } finally {
      active.current = false;
      setBusy(false);
    }
    await refresh();
  }
  function action(label: string, a: string, revision?: number) {
    return (
      <button
        className={['stop', 'remove'].includes(a) ? styles.danger : undefined}
        key={a}
        type="button"
        disabled={busy}
        onClick={() => ask({ action: a, revision })}
      >
        {label}
      </button>
    );
  }
  const setup = !installed || maintenance;
  return (
    <div className={styles.page}>
      <section>
        <div className={styles.bar}>
          <h3>HAProxy gateway</h3>
          <strong
            className={data.Status === 'Synced' ? styles.healthy : undefined}
          >
            {data.Status}
          </strong>
          {installed && (
            <span>
              <span className={styles.badge}>
                {hostMode ? 'Host network' : 'Bridge network'}
              </span>{' '}
              {data.Pair.Address}:{data.Pair.Port}{' '}
              {data.Pair.HTTPSPort > 0 && ' · HTTPS :' + data.Pair.HTTPSPort} ·
              Revision {data.Applied.Number} · Config version {data.Version}
              {data.Pair.DNSServers && ' · DNS ' + data.Pair.DNSServers}
            </span>
          )}
          <label>
            Refresh
            <select
              value={delay}
              onChange={(e) => changeDelay(Number(e.target.value))}
            >
              {[30, 60, 120, 300, 0].map((n) => (
                <option value={n} key={n}>
                  {n ? n + 's' : 'Off'}
                </option>
              ))}
            </select>
          </label>
          <button type="button" disabled={busy} onClick={refresh}>
            Refresh now
          </button>
          {stackId && (
            <Link
              to="portainer.traffic"
              params={{ environmentId: id }}
              data-cy="open-gateway"
            >
              Manage gateway →
            </Link>
          )}
        </div>
        {data.Pending && (
          <p role="alert">
            Revision {data.Pending.Number} is awaiting verification. Refresh to
            check the running configuration.
          </p>
        )}
        {data.Problem && <p role="alert">{data.Problem}</p>}
        {data.Forgettable && !stackId && (
          <div className={styles.bar}>
            {action('Forget gateway record', 'forget')}
            <small>
              Use only when the Docker host is lost or was reinstalled. Nothing
              is removed from Docker.
            </small>
          </div>
        )}
        {installed && !stackId && (
          <div className={styles.bar}>
            {data.Running ? (
              <>
                {action('Restart', 'restart')}
                {action('Stop', 'stop')}
              </>
            ) : (
              <>
                {action('Start', 'start')}
                {data.Status !== 'Stopped' && action('Stop components', 'stop')}
                {action('Repair', 'repair')}
                <button
                  disabled={busy}
                  onClick={() => {
                    update(gatewayFromPair(data.Pair));
                    check(undefined);
                    ask(undefined);
                    maintain(!maintenance);
                  }}
                  type="button"
                >
                  {maintenance ? 'Cancel' : 'Change images or settings'}
                </button>
                {action('Uninstall', 'remove')}
              </>
            )}
            <small>
              {data.Pair.ProxyImage} · {data.Pair.APIImage}
              {data.Pair.Runtime && !stackId && (
                <SettingsSummary
                  options={data.Pair.Runtime}
                  networkLabel={hostMode ? 'host' : undefined}
                />
              )}
              {data.Reload && <span> · Reload {data.Reload}</span>}
            </small>
          </div>
        )}
      </section>
      <fieldset disabled={busy}>
        {setup && !stackId && (
          <section>
            <h4>
              {installed ? 'Image and container settings' : 'Install HAProxy'}
            </h4>
            <p>
              Load the gateway and helper images on the target host before using
              the defaults. Publish on a private LAN address of this Docker
              host. Management uses a private Unix socket.
            </p>
            <div className={styles.grid}>
              <label>
                Network mode
                <select
                  value={form.NetworkMode || 'bridge'}
                  onChange={(e) => {
                    const nextMode = e.target.value as 'bridge' | 'host';
                    check(undefined);
                    notify('');
                    ask(undefined);
                    update({
                      ...form,
                      NetworkMode: nextMode,
                    });
                  }}
                >
                  <option value="bridge" disabled={addressRequiresHost}>
                    Bridge (Compose ingress + shared HTTP proxy)
                    {addressRequiresHost
                      ? ' — requires private LAN IPv4'
                      : ''}
                  </option>
                  <option value="host">
                    Host (direct host ports + HTTP / TLS-SNI / TCP proxy)
                  </option>
                </select>
              </label>
              {(
                [
                  'Address',
                  'Port',
                  'HTTPSPort',
                  'DNSServers',
                  'ProxyImage',
                  'APIImage',
                ] as const
              ).map((k) => (
                <label key={k}>
                  {
                    {
                      Address: 'LAN IPv4 address',
                      Port: 'HTTP host port',
                      HTTPSPort: 'HTTPS host port (0 = off)',
                      DNSServers: 'Outbound DNS servers (optional)',
                      ProxyImage: 'HAProxy image',
                      APIImage: 'Data Plane API image',
                    }[k]
                  }
                  <input
                    disabled={installed && (k === 'Address' || k === 'Port')}
                    list={k.endsWith('Image') ? 'traffic-images' : undefined}
                    type={k.endsWith('Port') ? 'number' : 'text'}
                    value={form[k] ?? ''}
                    onChange={(e) => {
                      check(undefined);
                      notify('');
                      ask(undefined);
                      update({
                        ...form,
                        [k]: k.endsWith('Port')
                          ? Number(e.target.value)
                          : e.target.value,
                      });
                    }}
                    placeholder={
                      k === 'Address'
                        ? form.NetworkMode === 'host'
                          ? '0.0.0.0'
                          : '10.20.0.8'
                        : k === 'DNSServers'
                          ? 'Auto (/etc/resolv.conf) · e.g. 8.8.8.8:53'
                          : 'Default · local or registry image'
                    }
                  />
                </label>
              ))}
            </div>
            {form.NetworkMode === 'host' && !installed && (
              <p>
                Host mode binds HAProxy directly on host interfaces (supports
                ports &lt; 1024 via <code>CAP_NET_BIND_SERVICE</code>). Use{' '}
                <code>0.0.0.0</code> so internal Docker containers reach HAProxy
                via <code>host-gateway</code> while LAN clients reach the host
                IP. Set HTTPS host port to <code>0</code> if you want TLS-SNI
                passthrough on port <code>443</code>.
              </p>
            )}
            {addressRequiresHost && (
              <p>
                This gateway is bound to <code>{data.Pair.Address}</code>, which
                requires Host mode. Uninstall and reinstall on a private LAN
                IPv4 address to switch to Bridge mode.
              </p>
            )}
            {maintenanceModeConflict && (
              <p role="alert">{maintenanceModeConflict}</p>
            )}
            <p>
              Leave image fields blank for local defaults or choose a local
              reference or custom registry tag or digest. Use only trusted
              images.
            </p>
            {installed && (
              <p role="alert">
                Traffic stays offline during replacement. Allow up to two
                minutes for verification.
              </p>
            )}
            <label>
              <span>
                <input
                  type="checkbox"
                  checked={pull}
                  onChange={(ev) => {
                    setPull(ev.target.checked);
                    check(undefined);
                    ask(undefined);
                  }}
                />{' '}
                Pull custom images again before checking
              </span>
            </label>
            <ContainerSettings
              service="HAProxy"
              environmentId={id}
              value={form.Runtime}
              disabled={busy}
              disableNetwork={form.NetworkMode === 'host'}
              networkLabel={form.NetworkMode === 'host' ? 'host' : undefined}
              onChange={(Runtime) => {
                check(undefined);
                notify('');
                ask(undefined);
                update({ ...form, Runtime });
              }}
            />
            {checked && (
              <pre>
                HAProxy {checked.ProxyID}
                {'\n'}Data Plane API {checked.APIID}
              </pre>
            )}
            {images.isError && (
              <p role="alert">
                Could not load local images. Enter a trusted image reference or
                refresh the list.
              </p>
            )}
            <datalist id="traffic-images">
              {images.data?.map((i) => (
                <option key={i} value={i} />
              ))}
            </datalist>
            <div className={styles.bar}>
              <button type="button" onClick={() => images.refetch()}>
                Refresh images
              </button>
              <button
                type="button"
                disabled={
                  !form.Address ||
                  Boolean(maintenanceModeConflict) ||
                  !!settingsError(form.Runtime)
                }
                onClick={() => run('preflight')}
              >
                Check compatibility
              </button>
              {checked &&
                action(
                  installed ? 'Replace pair' : 'Install HAProxy',
                  installed ? 'change-images' : 'install'
                )}
            </div>
          </section>
        )}
        {installed && (
          <>
            {!stackId && !!data.Proposals?.length && (
              <section>
                <h4>Route requests</h4>
                {data.Proposals.map((p) => (
                  <div className={styles.bar} key={p.ID}>
                    <strong>
                      {p.Route.Host}
                      {p.Route.Path}
                    </strong>
                    <span>
                      Stack {p.StackID} · {p.Route.Source.split('/').pop()}:
                      {p.Route.Port} · User {p.Author} · Revision {p.Base}{' '}
                      {p.Commit && ' · ' + p.Commit.slice(0, 12)}
                    </span>
                    <button
                      type="button"
                      disabled={hasEdits || p.Base !== data.Applied.Number}
                      onClick={() => run('preview', undefined, p.ID)}
                    >
                      Review request
                    </button>
                    <button
                      type="button"
                      className={styles.danger}
                      disabled={hasEdits}
                      onClick={() =>
                        ask({ action: 'reject', proposalId: p.ID })
                      }
                    >
                      Reject
                    </button>
                  </div>
                ))}
              </section>
            )}
            {!stackId && hostMode && (
              <ProxyMatrix
                proxies={proxyList}
                edited={proxies !== undefined}
                hostMode={hostMode}
                gatewayAddress={data.Pair.Address}
                gatewayPort={data.Pair.Port}
                httpsPort={data.Pair.HTTPSPort}
                dnsServers={data.Pair.DNSServers}
                certificates={data.Certificates || []}
                health={data.ProxyHealth || undefined}
                disabled={busy || !!proposal}
                onChange={changeProxies}
              />
            )}
            <section>
              <div className={styles.bar}>
                <h4>Routes</h4>
                {data.Pair.Proxy &&
                  data.Pair.Exportable &&
                  (data.Applied.Routes?.some(
                    (r) => !r.Disabled && r.AccessLog
                  ) ||
                    data.Applied.Proxies?.some(
                      (p) => !p.Disabled && p.AccessLog
                    )) && (
                    <Link
                      data-cy="traffic-log-export"
                      to="portainer.logMappings"
                      params={{
                        environmentId: id,
                        containerId: data.Pair.Proxy,
                      }}
                    >
                      Configure Vector export →
                    </Link>
                  )}
                <button
                  className={styles.primary}
                  type="button"
                  disabled={hostMode || !choices.length || !!proposal}
                  onClick={() =>
                    change([...list, { ...empty, Source: choices[0].ID }])
                  }
                >
                  + Add route
                </button>
                {hasSavedDraft && !stackId && !proposal && (
                  <button
                    type="button"
                    onClick={() => {
                      if (generation === undefined) setGen(current.Generation);
                      edit(data.Draft ?? data.Applied.Routes ?? []);
                      editProxies(
                        data.DraftProxies ?? data.Applied.Proxies ?? []
                      );
                      setPreview('');
                      setPins(undefined);
                      setProposal('');
                      ask(undefined);
                      notify('');
                    }}
                  >
                    Load saved draft
                  </button>
                )}
                {hasEdits && (
                  <button type="button" onClick={reset}>
                    Discard edits
                  </button>
                )}
              </div>
              {hostMode && (
                <p>
                  This gateway runs in <strong>Host</strong> network mode.
                  Compose ingress network routes require Bridge mode; configure
                  HTTP, TLS-SNI, or TCP forwarding in the Inbound → Outbound
                  proxy matrix above (use <code>127.0.0.1:&lt;port&gt;</code> to
                  reach locally published containers).
                </p>
              )}
              {data.Pair.Proxy &&
                !data.Pair.Exportable &&
                (list.some((r) => r.AccessLog) ||
                  proxyList.some((p) => p.AccessLog)) && (
                  <p role="alert">
                    This gateway predates Vector export. Stop and repair the
                    pair to enable the proxy as a log source.
                  </p>
                )}
              {!hostMode && !choices.length && (
                <p>No running Compose services found.</p>
              )}
              {list.map((r, i) => {
                const src = sources.find((s) => s.ID === r.Source);
                if (stackId && !r.Source.startsWith(String(stackId) + '/'))
                  return null;
                const canary =
                  !routes && !r.Disabled && r.Canary
                    ? data.CanaryHealth?.[r.Host + r.Path]
                    : undefined;
                const certificate = data.Certificates?.find(
                  (c) => c.ID === r.Certificate
                );
                const stats =
                  !routes && !r.Disabled
                    ? data.Health?.[r.Host + r.Path]
                    : undefined;
                function patch(partial: Partial<Route>) {
                  change(
                    list.map((item, index) =>
                      index === i ? { ...item, ...partial } : item
                    )
                  );
                }
                return (
                  <details key={i} open={routes !== undefined}>
                    <summary>
                      {r.Host || 'New route'}
                      {r.Path} →{' '}
                      {src ? src.Stack + ' / ' + src.Service : r.Source}:
                      {r.Port} ·{' '}
                      {r.Disabled
                        ? 'Disabled'
                        : src?.Ready
                          ? 'Network ready'
                          : 'Network required'}
                      {stats && (
                        <span
                          className={
                            stats.Healthy ? styles.healthy : styles.offline
                          }
                        >
                          {stats.Healthy === 0
                            ? 'Degraded'
                            : stats.Healthy + ' healthy'}{' '}
                          · {stats.Sessions} active sessions · {stats.Total}{' '}
                          total · {stats.Errors} HTTP 5xx
                        </span>
                      )}
                      {r.Maintenance && (
                        <span className={styles.offline}>Maintenance</span>
                      )}
                      {r.Certificate && (
                        <span
                          className={
                            !certificate || certificate.Expiring
                              ? styles.offline
                              : styles.healthy
                          }
                        >
                          HTTPS ·{' '}
                          {certificate
                            ? 'expires ' +
                              new Date(
                                certificate.Expires * 1000
                              ).toLocaleDateString()
                            : 'bundle unavailable'}
                        </span>
                      )}
                      {r.Canary && (
                        <span
                          className={
                            canary?.Healthy ? styles.healthy : styles.offline
                          }
                        >
                          Canary {r.CanaryPercent}% ·{' '}
                          {canary
                            ? canary.Healthy +
                              ' healthy · ' +
                              canary.Total +
                              ' total · ' +
                              canary.Errors +
                              ' HTTP 5xx'
                            : 'health unknown'}
                        </span>
                      )}
                      {!routes && !stats && !r.Disabled && ' · Health unknown'}
                    </summary>
                    {src && (
                      <>
                        <Link
                          data-cy="traffic-stack"
                          to="docker.stacks.stack"
                          params={{
                            endpointId: id,
                            name: src.Stack,
                            id: src.StackID,
                            type: 2,
                            regular: true,
                            external: false,
                            orphaned: false,
                            tab: 'traffic',
                          }}
                        >
                          {src.Stack} · {src.Replicas}{' '}
                          {src.Replicas === 1 ? 'replica' : 'replicas'}
                        </Link>
                        <Link
                          to="docker.stacks.stack"
                          data-cy="traffic-deployment"
                          params={{
                            endpointId: id,
                            id: src.StackID,
                            type: 2,
                            regular: true,
                            name: src.Stack,
                            external: false,
                            orphaned: false,
                            tab: 'deployments',
                          }}
                        >
                          {' '}
                          ·{' '}
                          {src.Commit
                            ? 'Deployment ' + src.Commit.slice(0, 12)
                            : 'Deployments'}
                        </Link>
                        {src.Published && (
                          <p role="alert">
                            Direct host ports can bypass gateway policies.
                          </p>
                        )}
                        {!src.Ready && (
                          <>
                            <p>
                              Merge this network into Compose, preserving
                              existing networks. Redeploy through your usual
                              workflow. Maximum 16 replicas.
                            </p>
                            <pre>{src.Compose}</pre>
                          </>
                        )}
                      </>
                    )}
                    <fieldset disabled={!!proposal}>
                      <div className={styles.grid}>
                        <label>
                          Stack / Service
                          <select
                            value={r.Source}
                            onChange={(e) =>
                              patch({
                                Source: e.target.value,
                                Canary: '',
                                CanaryPercent: 0,
                                CanaryPort: 0,
                              })
                            }
                          >
                            {!src && (
                              <option value={r.Source}>Unavailable</option>
                            )}
                            {choices.map((s) => (
                              <option key={s.ID} value={s.ID}>
                                {s.Stack} / {s.Service}
                              </option>
                            ))}
                          </select>
                        </label>
                        {(
                          [
                            'Host',
                            'Path',
                            'Port',
                            'Check',
                            'Limit',
                            'Window',
                            'Timeout',
                            'Methods',
                            'Allow',
                            'Deny',
                          ] as const
                        ).map((k) => (
                          <label key={k}>
                            {
                              {
                                Host: 'Hostname',
                                Path: 'Path prefix',
                                Port: 'Target port',
                                Check: 'Health check path',
                                Limit: 'Requests per IP (0 = off)',
                                Window: 'Window (s)',
                                Timeout: 'Server timeout (s)',
                                Methods: 'Allowed methods',
                                Allow: 'Allow CIDRs',
                                Deny: 'Deny CIDRs',
                              }[k]
                            }
                            <input
                              type={
                                typeof r[k] === 'number' ? 'number' : 'text'
                              }
                              value={r[k]}
                              onChange={(e) =>
                                patch({
                                  [k]:
                                    typeof r[k] === 'number'
                                      ? Number(e.target.value)
                                      : e.target.value,
                                })
                              }
                            />
                          </label>
                        ))}
                        <label>
                          Balance
                          <select
                            value={r.Balance}
                            onChange={(e) => patch({ Balance: e.target.value })}
                          >
                            <option value="roundrobin">Round robin</option>
                            <option value="leastconn">Least connections</option>
                          </select>
                        </label>
                      </div>
                      <RoutePolicy
                        route={r}
                        certificates={data.Certificates || []}
                        sources={choices}
                        httpsPort={data.Pair.HTTPSPort}
                        patch={patch}
                      />
                      <div className={styles.bar}>
                        <button
                          type="button"
                          onClick={() => patch({ Disabled: !r.Disabled })}
                        >
                          {r.Disabled ? 'Enable' : 'Disable'}
                        </button>
                        <button
                          type="button"
                          className={styles.danger}
                          onClick={() => change(list.filter((_, n) => n !== i))}
                        >
                          Remove route
                        </button>
                      </div>
                    </fieldset>
                  </details>
                );
              })}
            </section>
            {!stackId && !hostMode && (
              <ProxyMatrix
                proxies={proxyList}
                edited={proxies !== undefined}
                hostMode={hostMode}
                gatewayAddress={data.Pair.Address}
                gatewayPort={data.Pair.Port}
                httpsPort={data.Pair.HTTPSPort}
                dnsServers={data.Pair.DNSServers}
                certificates={data.Certificates || []}
                health={data.ProxyHealth || undefined}
                disabled={busy || !!proposal}
                onChange={changeProxies}
              />
            )}
            {(stale || hasEdits || preview) && (
              <section>
                {stale ? (
                  <p role="alert">Gateway changed. Discard edits and reload.</p>
                ) : (
                  hasEdits && (
                    <div className={styles.bar}>
                      {!proposal && (
                        <>
                          <button type="button" onClick={() => run('draft')}>
                            Save draft
                          </button>
                          <button type="button" onClick={() => run('preview')}>
                            Review configuration
                          </button>
                        </>
                      )}
                      {preview &&
                        action(
                          proposal ? 'Approve and apply' : 'Apply routes',
                          'apply'
                        )}
                      <button type="button" onClick={reset}>
                        Discard edits
                      </button>
                    </div>
                  )
                )}
                {preview && (
                  <>
                    <h5>Route changes</h5>
                    <pre>
                      {changes(
                        data.Applied.Routes || [],
                        list,
                        data.Applied.Proxies || [],
                        proxyList
                      )}
                    </pre>
                    <h5>Proposed HAProxy configuration</h5>
                    <pre>{preview}</pre>
                  </>
                )}
              </section>
            )}
            {!stackId && (
              <section>
                <h4>Configuration history</h4>
                <small>
                  Rollback changes routing only. It preserves the current
                  application deployment.
                </small>
                {data.History?.map((r) => (
                  <div key={r.Number} className={styles.bar}>
                    <span title={r.Hash}>Revision {r.Number}</span> ·{' '}
                    {new Date(r.Created * 1000).toLocaleString()} ·{' '}
                    {r.Routes?.length || 0}{' '}
                    {r.Routes?.length === 1 ? 'route' : 'routes'}
                    {!!r.Proxies?.length &&
                      ` · ${r.Proxies.length} ${r.Proxies.length === 1 ? 'proxy rule' : 'proxy rules'}`}{' '}
                    · User {r.Actor}
                    {r.ProposalID && <small>Approved route request</small>}
                    {Object.entries(r.Deployments || {})
                      .filter(([, hash]) => hash)
                      .map(([key, hash]) => (
                        <small key={key}>
                          {key} · {hash.slice(0, 12)}
                        </small>
                      ))}
                    {r.Number !== data.Applied.Number &&
                      action('Roll back', 'rollback', r.Number)}
                  </div>
                ))}
                {!!data.Audit?.length && (
                  <details>
                    <summary>Audit trail</summary>
                    {data.Audit.map((item, i) => (
                      <div key={item.Operation + i} className={styles.bar}>
                        <small>
                          {new Date(item.At * 1000).toLocaleString()}
                        </small>
                        <span>
                          User {item.Actor} · {item.Action} · {item.Result} ·
                          Revision {item.Revision}
                        </span>
                        <small>{item.Operation}</small>
                      </div>
                    ))}
                  </details>
                )}
              </section>
            )}
          </>
        )}
      </fieldset>
      <div className={styles.notice} role="status">
        {busy ? 'Working…' : error || message}
        {pending && (
          <div className={styles.bar}>
            <b>
              {pending.action === 'forget'
                ? `Forget the gateway registered on Docker host ${data.HostID}? A gateway still running there keeps serving traffic, unmanaged.`
                : `Confirm ${pending.action} ${pending.revision ?? ''} on this host? Traffic may be interrupted.`}
            </b>
            <button type="button" onClick={() => ask(undefined)}>
              Cancel
            </button>
            <button
              type="button"
              className={styles.primary}
              disabled={busy || stale}
              onClick={() =>
                run(pending.action, pending.revision, pending.proposalId)
              }
            >
              Confirm
            </button>
          </div>
        )}
      </div>
    </div>
  );
}
