import { useMemo, useState } from 'react';

import { CopyButton } from '@@/buttons/CopyButton';

import type { Certificate } from './TrafficView';
import styles from './Traffic.module.css';

export type ProxyKind =
  | 'http_shared'
  | 'http_dedicated'
  | 'tls_sni'
  | 'tcp_dedicated';

export type ProxyTarget = {
  Address: string;
  Port: number;
  Weight?: number;
  Backup?: boolean;
  Check?: boolean;
  SSL?: boolean;
  Verify?: '' | 'none' | 'required';
  SNI?: string;
};

export type ProxyRoute = {
  ID?: string;
  Name?: string;
  Kind: ProxyKind;
  ListenAddress?: string;
  ListenPort?: number;
  Host?: string;
  Path?: string;
  Certificate?: string;
  Redirect?: boolean;
  HostHeader?: string;
  Balance?: string;
  CheckPath?: string;
  Timeout?: number;
  ConnectTimeout?: number;
  Methods?: string;
  Allow?: string;
  Deny?: string;
  Limit?: number;
  Window?: number;
  AccessLog?: boolean;
  Disabled?: boolean;
  Targets: ProxyTarget[];
};

export type BackendHealth = {
  Healthy: number;
  Sessions: number;
  Total: number;
  Errors: number;
};

const KIND_LABELS: Record<ProxyKind, string> = {
  http_shared: 'HTTP shared',
  http_dedicated: 'HTTP dedicated port',
  tls_sni: 'TLS-SNI passthrough',
  tcp_dedicated: 'Dedicated TCP port',
};

export function proxyRuleKey(p: ProxyRoute): string {
  if (p.ID) return p.ID;
  return `${p.Kind}|${p.ListenAddress || ''}:${p.ListenPort || 0}|${(p.Host || '').toLowerCase()}${p.Path || '/'}`;
}

function makeDefaultProxy(hostMode: boolean, index: number): ProxyRoute {
  const id = `proxy-${index + 1}`;
  if (hostMode) {
    return {
      ID: id,
      Name: '',
      Kind: 'tls_sni',
      ListenAddress: '',
      ListenPort: 443,
      Host: '',
      Balance: 'roundrobin',
      Timeout: 60,
      ConnectTimeout: 5,
      Allow: '',
      Deny: '',
      AccessLog: false,
      Disabled: false,
      Targets: [{ Address: '', Port: 443, Weight: 100, Check: true }],
    };
  }
  return {
    ID: id,
    Name: '',
    Kind: 'http_shared',
    Host: '',
    Path: '/',
    HostHeader: '',
    Balance: 'roundrobin',
    CheckPath: '',
    Timeout: 30,
    ConnectTimeout: 5,
    Methods: '',
    Allow: '',
    Deny: '',
    Limit: 0,
    Window: 10,
    AccessLog: false,
    Disabled: false,
    Targets: [
      { Address: '', Port: 443, Weight: 100, Check: true, SSL: true, Verify: 'required' },
    ],
  };
}

function switchKind(prev: ProxyRoute, nextKind: ProxyKind): ProxyRoute {
  const isNextHTTP =
    nextKind === 'http_shared' || nextKind === 'http_dedicated';
  const baseTargets = prev.Targets.length
    ? prev.Targets
    : [{ Address: '', Port: 443, Weight: 100, Check: true }];
  const targets =
    nextKind === 'tls_sni'
      ? baseTargets.map((t) => ({
          ...t,
          SSL: false,
          SNI: '',
          Verify: '' as const,
        }))
      : baseTargets;

  return {
    ...prev,
    Kind: nextKind,
    ListenAddress: nextKind === 'http_shared' ? '' : prev.ListenAddress || '',
    ListenPort:
      nextKind === 'http_shared'
        ? 0
        : prev.ListenPort ||
          (nextKind === 'tls_sni'
            ? 443
            : nextKind === 'http_dedicated'
              ? 8090
              : 5432),
    Host: nextKind === 'tcp_dedicated' ? '' : prev.Host || '',
    Path: isNextHTTP ? prev.Path || '/' : '',
    HostHeader: isNextHTTP ? prev.HostHeader || '' : '',
    CheckPath: isNextHTTP ? prev.CheckPath || '' : '',
    Methods: isNextHTTP ? prev.Methods || '' : '',
    Certificate: isNextHTTP ? prev.Certificate || '' : '',
    Redirect: nextKind === 'http_shared' ? Boolean(prev.Redirect) : false,
    Limit: isNextHTTP ? prev.Limit || 0 : 0,
    Targets: targets,
  };
}

function describeInbound(
  p: ProxyRoute,
  gatewayAddress: string,
  gatewayPort: number
) {
  const addr = p.ListenAddress || gatewayAddress || '0.0.0.0';
  switch (p.Kind) {
    case 'http_shared':
      return `${p.Host || 'new-host'}${p.Path || '/'} (:${gatewayPort})`;
    case 'http_dedicated':
      return `${addr}:${p.ListenPort || '?'} · ${p.Host || '*'}${p.Path || '/'}`;
    case 'tls_sni':
      return `${addr}:${p.ListenPort || 443} · SNI ${p.Host || 'domain'}`;
    case 'tcp_dedicated':
      return `${addr}:${p.ListenPort || '?'}`;
  }
}

function describeOutbound(p: ProxyRoute) {
  if (!p.Targets.length) return 'No targets';
  const first = p.Targets[0];
  const primary = `${first.Address || 'target'}:${first.Port || '?'}`;
  return p.Targets.length > 1
    ? `${primary} (+${p.Targets.length - 1})`
    : primary;
}

export function ProxyMatrix({
  proxies,
  edited,
  hostMode,
  gatewayAddress,
  gatewayPort,
  httpsPort,
  dnsServers,
  certificates,
  health,
  disabled,
  onChange,
}: {
  proxies: ProxyRoute[];
  edited: boolean;
  hostMode: boolean;
  gatewayAddress: string;
  gatewayPort: number;
  httpsPort: number;
  dnsServers?: string;
  certificates: Certificate[];
  health?: Record<string, BackendHealth>;
  disabled?: boolean;
  onChange: (next: ProxyRoute[]) => void;
}) {
  const [kindFilter, setKindFilter] = useState<'all' | ProxyKind>('all');
  const [search, setSearch] = useState('');

  const visible = useMemo(() => {
    const q = search.trim().toLowerCase();
    return proxies
      .map((rule, index) => ({ rule, index }))
      .filter(({ rule }) => {
        if (kindFilter !== 'all' && rule.Kind !== kindFilter) return false;
        if (!q) return true;
        return (
          (rule.Name || '').toLowerCase().includes(q) ||
          (rule.ID || '').toLowerCase().includes(q) ||
          (rule.Host || '').toLowerCase().includes(q) ||
          String(rule.ListenPort || '').includes(q) ||
          rule.Targets.some((t) =>
            `${t.Address}:${t.Port}`.toLowerCase().includes(q)
          )
        );
      });
  }, [proxies, kindFilter, search]);

  const extraHostsSnippet = useMemo(() => {
    const hosts = Array.from(
      new Set(
        proxies
          .filter(
            (p) =>
              !p.Disabled &&
              p.Kind !== 'tcp_dedicated' &&
              Boolean(p.Host?.trim())
          )
          .map((p) => p.Host!.trim().toLowerCase())
      )
    );
    if (!hosts.length) return '';
    const target =
      hostMode && (!gatewayAddress || gatewayAddress === '0.0.0.0')
        ? 'host-gateway'
        : gatewayAddress || 'host-gateway';
    const lines = hosts.map((h) => `      - "${h}:${target}"`).join('\n');
    return `services:\n  your-app:\n    extra_hosts:\n${lines}`;
  }, [proxies, hostMode, gatewayAddress]);

  return (
    <section>
      <div className={styles.bar}>
        <h4>Inbound → Outbound proxy matrix</h4>
        <span className={styles.badge}>
          {hostMode ? 'Host mode · All 4 modes' : 'Bridge mode · HTTP shared'}
        </span>
        <span className={styles.badge}>
          Outbound DNS: {dnsServers || 'Auto (/etc/resolv.conf)'}
        </span>
        <button
          className={styles.primary}
          type="button"
          disabled={disabled || proxies.length >= 32}
          onClick={() =>
            onChange([...proxies, makeDefaultProxy(hostMode, proxies.length)])
          }
        >
          + Add proxy rule
        </button>
      </div>

      <p>
        {hostMode
          ? 'Route internal Docker container traffic or LAN clients through HAProxy to real external domains or host ports. HAProxy resolves outbound domains via external_dns and forwards HTTP, TLS-SNI passthrough (no custom CA required), or raw TCP.'
          : 'Shared HTTP outbound rules run on the gateway HTTP/HTTPS listener. Switch the gateway to Host network mode (Stop → Change images or settings) to unlock TLS-SNI passthrough, dedicated HTTP ports, and dedicated TCP port forwarding.'}
      </p>

      {proxies.length > 0 && (
        <div className={styles.bar}>
          <label>
            Filter mode
            <select
              value={kindFilter}
              onChange={(e) =>
                setKindFilter(e.target.value as 'all' | ProxyKind)
              }
            >
              <option value="all">All modes ({proxies.length})</option>
              <option value="http_shared">HTTP shared</option>
              <option value="http_dedicated">HTTP dedicated port</option>
              <option value="tls_sni">TLS-SNI passthrough</option>
              <option value="tcp_dedicated">Dedicated TCP port</option>
            </select>
          </label>
          <label className={styles.grow}>
            Search proxy rules
            <input
              type="text"
              placeholder="Hostname, port, or target address"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </label>
        </div>
      )}

      {!proxies.length && (
        <p>
          No inbound/outbound proxy rules configured. Add a rule to proxy
          container calls (e.g. Container A → domain B → HAProxy → real IP).
        </p>
      )}

      {visible.map(({ rule: p, index: i }) => {
        const isHTTP =
          p.Kind === 'http_shared' || p.Kind === 'http_dedicated';
        const key = proxyRuleKey(p);
        const stats = !edited && !p.Disabled ? health?.[key] : undefined;
        const anyCheck = p.Targets.some((t) => t.Check);
        const cert = certificates.find((c) => c.ID === p.Certificate);

        function patch(partial: Partial<ProxyRoute>) {
          onChange(
            proxies.map((item, idx) =>
              idx === i ? { ...item, ...partial } : item
            )
          );
        }

        function patchTarget(ti: number, partial: Partial<ProxyTarget>) {
          patch({
            Targets: p.Targets.map((t, idx) =>
              idx === ti ? { ...t, ...partial } : t
            ),
          });
        }

        return (
          <details key={p.ID || i} open={edited}>
            <summary>
              <span className={styles.kindTag}>{KIND_LABELS[p.Kind]}</span>
              {p.Name ? `${p.Name} · ` : ''}
              {describeInbound(p, gatewayAddress, gatewayPort)} →{' '}
              {describeOutbound(p)}
              {p.Disabled ? (
                <span className={styles.offline}>Disabled</span>
              ) : stats ? (
                anyCheck ? (
                  <span
                    className={
                      stats.Healthy ? styles.healthy : styles.offline
                    }
                  >
                    {stats.Healthy === 0
                      ? 'Degraded'
                      : `${stats.Healthy} healthy`}{' '}
                    · {stats.Sessions} active · {stats.Total} total
                    {isHTTP ? ` · ${stats.Errors} HTTP 5xx` : ''}
                  </span>
                ) : (
                  <span className={styles.healthy}>
                    Active (no probe) · {stats.Sessions} active · {stats.Total}{' '}
                    total
                  </span>
                )
              ) : null}
            </summary>

            <fieldset disabled={disabled}>
              <div className={styles.grid}>
                <label>
                  Proxy mode
                  <select
                    value={p.Kind}
                    onChange={(e) =>
                      patch(switchKind(p, e.target.value as ProxyKind))
                    }
                  >
                    <option value="http_shared">
                      HTTP shared (gateway port :{gatewayPort})
                    </option>
                    <option value="http_dedicated" disabled={!hostMode}>
                      HTTP dedicated port{!hostMode ? ' (Host mode)' : ''}
                    </option>
                    <option value="tls_sni" disabled={!hostMode}>
                      TLS-SNI passthrough{!hostMode ? ' (Host mode)' : ''}
                    </option>
                    <option value="tcp_dedicated" disabled={!hostMode}>
                      Dedicated TCP port{!hostMode ? ' (Host mode)' : ''}
                    </option>
                  </select>
                </label>

                <label>
                  Rule name
                  <input
                    type="text"
                    placeholder="Partner API outbound"
                    value={p.Name || ''}
                    onChange={(e) => patch({ Name: e.target.value })}
                  />
                </label>

                <label>
                  Rule ID
                  <input
                    type="text"
                    placeholder="partner-api"
                    value={p.ID || ''}
                    onChange={(e) => patch({ ID: e.target.value })}
                  />
                </label>

                {p.Kind !== 'http_shared' && (
                  <>
                    <label>
                      Listen address
                      <input
                        type="text"
                        placeholder={gatewayAddress || '0.0.0.0'}
                        value={p.ListenAddress || ''}
                        onChange={(e) =>
                          patch({ ListenAddress: e.target.value })
                        }
                      />
                    </label>
                    <label>
                      Listen port
                      <input
                        type="number"
                        min={1}
                        max={65535}
                        value={p.ListenPort || ''}
                        onChange={(e) =>
                          patch({ ListenPort: Number(e.target.value) })
                        }
                      />
                    </label>
                  </>
                )}

                {p.Kind !== 'tcp_dedicated' && (
                  <label>
                    {p.Kind === 'tls_sni'
                      ? 'TLS SNI hostname'
                      : p.Kind === 'http_dedicated'
                        ? 'Inbound hostname (blank = any)'
                        : 'Inbound hostname'}
                    <input
                      type="text"
                      placeholder="api.partner.com"
                      value={p.Host || ''}
                      onChange={(e) => patch({ Host: e.target.value })}
                    />
                  </label>
                )}

                {isHTTP && (
                  <>
                    <label>
                      Path prefix
                      <input
                        type="text"
                        placeholder="/"
                        value={p.Path || '/'}
                        onChange={(e) => patch({ Path: e.target.value })}
                      />
                    </label>
                    <label>
                      Outbound Host header rewrite
                      <input
                        type="text"
                        placeholder="Optional · e.g. api.partner.com"
                        value={p.HostHeader || ''}
                        onChange={(e) => patch({ HostHeader: e.target.value })}
                      />
                    </label>
                    <label>
                      HTTP health check path
                      <input
                        type="text"
                        placeholder="Optional · e.g. /health"
                        value={p.CheckPath || ''}
                        onChange={(e) => patch({ CheckPath: e.target.value })}
                      />
                    </label>
                    <label>
                      Inbound TLS certificate
                      <select
                        disabled={p.Kind === 'http_shared' && !httpsPort}
                        value={p.Certificate || ''}
                        onChange={(e) =>
                          patch({
                            Certificate: e.target.value,
                            Redirect:
                              p.Kind === 'http_shared' &&
                              Boolean(e.target.value),
                          })
                        }
                      >
                        <option value="">Plain HTTP</option>
                        {p.Certificate && !cert && (
                          <option value={p.Certificate}>
                            Bundle unavailable
                          </option>
                        )}
                        {certificates.map((c) => (
                          <option key={c.ID} value={c.ID}>
                            {c.Name} · {c.Names.join(', ')} ·{' '}
                            {c.ID.slice(0, 12)}
                          </option>
                        ))}
                      </select>
                    </label>
                  </>
                )}
              </div>

              <div className={styles.policy}>
                <div className={styles.bar}>
                  <h5>Outbound targets (resolved via external_dns)</h5>
                  <button
                    type="button"
                    disabled={p.Targets.length >= 8}
                    onClick={() =>
                      patch({
                        Targets: [
                          ...p.Targets,
                          {
                            Address: '',
                            Port:
                              p.Kind === 'tls_sni'
                                ? 443
                                : p.ListenPort || 8080,
                            Weight: 100,
                            Check: true,
                          },
                        ],
                      })
                    }
                  >
                    + Add target
                  </button>
                </div>

                {p.Targets.map((t, ti) => (
                  <div key={ti} className={styles.targetRow}>
                    <label className={styles.grow}>
                      Target IP or domain
                      <input
                        type="text"
                        placeholder="api.partner.com or 127.0.0.1"
                        value={t.Address}
                        onChange={(e) =>
                          patchTarget(ti, { Address: e.target.value })
                        }
                      />
                    </label>
                    <label>
                      Target port
                      <input
                        type="number"
                        min={1}
                        max={65535}
                        value={t.Port}
                        onChange={(e) =>
                          patchTarget(ti, { Port: Number(e.target.value) })
                        }
                      />
                    </label>
                    <label>
                      Weight
                      <input
                        type="number"
                        min={1}
                        max={256}
                        value={t.Weight ?? 100}
                        onChange={(e) =>
                          patchTarget(ti, { Weight: Number(e.target.value) })
                        }
                      />
                    </label>
                    {p.Kind !== 'tls_sni' && t.SSL && (
                      <>
                        <label>
                          Upstream TLS verify
                          <select
                            value={t.Verify || 'none'}
                            onChange={(e) =>
                              patchTarget(ti, {
                                Verify: e.target.value as 'none' | 'required',
                              })
                            }
                          >
                            <option value="required">Required (CA)</option>
                            <option value="none">None (self-signed)</option>
                          </select>
                        </label>
                        <label>
                          Upstream SNI
                          <input
                            type="text"
                            placeholder="Default: target domain"
                            value={t.SNI || ''}
                            onChange={(e) =>
                              patchTarget(ti, { SNI: e.target.value })
                            }
                          />
                        </label>
                      </>
                    )}
                    <div className={styles.actions}>
                      <label>
                        <input
                          type="checkbox"
                          checked={Boolean(t.Check)}
                          onChange={(e) =>
                            patchTarget(ti, { Check: e.target.checked })
                          }
                        />{' '}
                        Health check
                      </label>
                      <label>
                        <input
                          type="checkbox"
                          checked={Boolean(t.Backup)}
                          onChange={(e) =>
                            patchTarget(ti, { Backup: e.target.checked })
                          }
                        />{' '}
                        Backup
                      </label>
                      {p.Kind !== 'tls_sni' && (
                        <label>
                          <input
                            type="checkbox"
                            checked={Boolean(t.SSL)}
                            onChange={(e) =>
                              patchTarget(ti, {
                                SSL: e.target.checked,
                                Verify: e.target.checked
                                  ? t.Verify || 'required'
                                  : '',
                              })
                            }
                          />{' '}
                          Upstream SSL
                        </label>
                      )}
                      {p.Targets.length > 1 && (
                        <button
                          type="button"
                          className={styles.danger}
                          onClick={() =>
                            patch({
                              Targets: p.Targets.filter((_, idx) => idx !== ti),
                            })
                          }
                        >
                          Remove target
                        </button>
                      )}
                    </div>
                  </div>
                ))}

                <h5>Policy and timeouts</h5>
                <div className={styles.grid}>
                  <label>
                    Balance
                    <select
                      value={p.Balance || 'roundrobin'}
                      onChange={(e) => patch({ Balance: e.target.value })}
                    >
                      <option value="roundrobin">Round robin</option>
                      <option value="leastconn">Least connections</option>
                    </select>
                  </label>
                  <label>
                    Connect timeout (s)
                    <input
                      type="number"
                      min={1}
                      max={60}
                      value={p.ConnectTimeout ?? 5}
                      onChange={(e) =>
                        patch({ ConnectTimeout: Number(e.target.value) })
                      }
                    />
                  </label>
                  <label>
                    Server timeout (s)
                    <input
                      type="number"
                      min={1}
                      max={3600}
                      value={p.Timeout ?? 30}
                      onChange={(e) =>
                        patch({ Timeout: Number(e.target.value) })
                      }
                    />
                  </label>
                  <label>
                    Allow CIDRs
                    <input
                      type="text"
                      placeholder="172.16.0.0/12"
                      value={p.Allow || ''}
                      onChange={(e) => patch({ Allow: e.target.value })}
                    />
                  </label>
                  <label>
                    Deny CIDRs
                    <input
                      type="text"
                      placeholder="10.1.0.0/16"
                      value={p.Deny || ''}
                      onChange={(e) => patch({ Deny: e.target.value })}
                    />
                  </label>
                  {isHTTP && (
                    <>
                      <label>
                        Allowed methods
                        <input
                          type="text"
                          placeholder="GET,POST"
                          value={p.Methods || ''}
                          onChange={(e) => patch({ Methods: e.target.value })}
                        />
                      </label>
                      <label>
                        Requests per IP (0 = off)
                        <input
                          type="number"
                          min={0}
                          max={1000000}
                          value={p.Limit ?? 0}
                          onChange={(e) =>
                            patch({ Limit: Number(e.target.value) })
                          }
                        />
                      </label>
                      <label>
                        Window (s)
                        <input
                          type="number"
                          min={1}
                          max={3600}
                          value={p.Window ?? 10}
                          onChange={(e) =>
                            patch({ Window: Number(e.target.value) })
                          }
                        />
                      </label>
                    </>
                  )}
                </div>

                <div className={styles.actions}>
                  <label>
                    <input
                      type="checkbox"
                      checked={Boolean(p.AccessLog)}
                      onChange={(e) => patch({ AccessLog: e.target.checked })}
                    />{' '}
                    {isHTTP ? 'Write JSON access logs' : 'Write TCP logs'}
                  </label>
                  {p.Kind === 'http_shared' && p.Certificate && (
                    <label>
                      <input
                        type="checkbox"
                        checked={Boolean(p.Redirect)}
                        onChange={(e) => patch({ Redirect: e.target.checked })}
                      />{' '}
                      Redirect HTTP to HTTPS
                    </label>
                  )}
                </div>
              </div>

              <div className={styles.bar}>
                <button
                  type="button"
                  onClick={() => patch({ Disabled: !p.Disabled })}
                >
                  {p.Disabled ? 'Enable' : 'Disable'}
                </button>
                <button
                  type="button"
                  className={styles.danger}
                  onClick={() =>
                    onChange(proxies.filter((_, idx) => idx !== i))
                  }
                >
                  Remove proxy rule
                </button>
              </div>
            </fieldset>
          </details>
        );
      })}

      {extraHostsSnippet && (
        <div className={styles.snippet}>
          <div className={styles.bar}>
            <strong>
              Internal Docker container snippet (Container A → HAProxy → real
              outbound domain)
            </strong>
            <CopyButton
              copyText={extraHostsSnippet}
              data-cy="copy-extra-hosts"
            >
              Copy snippet
            </CopyButton>
          </div>
          <small>
            Add this block to internal containers so calls to these domains go
            to HAProxy, which resolves the real IP via external_dns and forwards
            outbound.
          </small>
          <pre>{extraHostsSnippet}</pre>
        </div>
      )}
    </section>
  );
}
