import { useMemo, useRef, useState } from 'react';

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

function allPrimaryChecked(p: ProxyRoute): boolean {
  const primaries = p.Targets.filter((t) => !t.Backup);
  const pool = primaries.length ? primaries : p.Targets;
  return pool.length > 0 && pool.every((t) => Boolean(t.Check));
}

function nextUniqueProxyId(existing: ProxyRoute[]): string {
  const used = new Set(existing.map((p) => p.ID).filter(Boolean));
  let n = 1;
  while (used.has(`proxy-${n}`)) {
    n += 1;
  }
  return `proxy-${n}`;
}

function makeDefaultProxy(
  hostMode: boolean,
  existing: ProxyRoute[],
  preferredKind?: ProxyKind
): ProxyRoute {
  const id = nextUniqueProxyId(existing);
  const kind: ProxyKind =
    preferredKind && (hostMode || preferredKind === 'http_shared')
      ? preferredKind
      : hostMode
        ? 'tls_sni'
        : 'http_shared';

  if (kind === 'tls_sni') {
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
  if (kind === 'tcp_dedicated') {
    return {
      ID: id,
      Name: '',
      Kind: 'tcp_dedicated',
      ListenAddress: '',
      ListenPort: 5432,
      Balance: 'leastconn',
      Timeout: 60,
      ConnectTimeout: 5,
      Allow: '',
      Deny: '',
      AccessLog: false,
      Disabled: false,
      Targets: [{ Address: '', Port: 5432, Weight: 100, Check: true }],
    };
  }
  if (kind === 'http_dedicated') {
    return {
      ID: id,
      Name: '',
      Kind: 'http_dedicated',
      ListenAddress: '',
      ListenPort: 8090,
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
      Targets: [{ Address: '', Port: 8080, Weight: 100, Check: true }],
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
      {
        Address: '',
        Port: 443,
        Weight: 100,
        Check: true,
        SSL: true,
        Verify: 'required',
      },
    ],
  };
}

function switchKind(
  prev: ProxyRoute,
  nextKind: ProxyKind,
  httpsPort: number
): ProxyRoute {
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

  const canKeepCert =
    isNextHTTP && (nextKind === 'http_dedicated' || httpsPort > 0);
  const nextCert = canKeepCert ? prev.Certificate || '' : '';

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
    Certificate: nextCert,
    Redirect:
      nextKind === 'http_shared' && Boolean(nextCert) && Boolean(prev.Redirect),
    Limit: isNextHTTP ? prev.Limit || 0 : 0,
    Targets: targets,
  };
}

function parseIntInput(raw: string): number | undefined {
  if (raw.trim() === '') return undefined;
  const n = Number(raw);
  return Number.isFinite(n) ? Math.trunc(n) : undefined;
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

function isLoopbackAddress(addr: string) {
  return addr === '127.0.0.1' || addr.startsWith('127.') || addr === '::1';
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

  // Stable client-side React keys per slot so editing Rule ID never remounts
  // the <details> card or drops input focus.
  const seqRef = useRef(0);
  const [rowKeys, setRowKeys] = useState<string[]>(() =>
    proxies.map((_, idx) => `px-init-${idx}`)
  );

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

  const extraHostsInfo = useMemo(() => {
    const mappings = new Map<string, string>();
    const loopbackSkipped: string[] = [];
    const nonStandardPorts = new Set<string>();

    proxies.forEach((p) => {
      if (p.Disabled || p.Kind === 'tcp_dedicated' || !p.Host?.trim()) {
        return;
      }
      const host = p.Host.trim().toLowerCase();
      const bindAddr =
        p.Kind === 'http_shared'
          ? gatewayAddress || ''
          : p.ListenAddress?.trim() || gatewayAddress || '';

      if (isLoopbackAddress(bindAddr)) {
        if (!loopbackSkipped.includes(host)) loopbackSkipped.push(host);
        return;
      }

      const target =
        !bindAddr || bindAddr === '0.0.0.0' ? 'host-gateway' : bindAddr;
      if (!mappings.has(host)) {
        mappings.set(host, target);
      }

      if (p.Kind === 'http_shared') {
        if (p.Certificate && httpsPort && httpsPort !== 443) {
          nonStandardPorts.add(`https://${host}:${httpsPort}`);
        } else if (!p.Certificate && gatewayPort && gatewayPort !== 80) {
          nonStandardPorts.add(`http://${host}:${gatewayPort}`);
        }
      } else if (p.Kind === 'tls_sni' && p.ListenPort && p.ListenPort !== 443) {
        nonStandardPorts.add(`https://${host}:${p.ListenPort}`);
      } else if (p.Kind === 'http_dedicated' && p.ListenPort) {
        const expected = p.Certificate ? 443 : 80;
        if (p.ListenPort !== expected) {
          nonStandardPorts.add(
            `${p.Certificate ? 'https' : 'http'}://${host}:${p.ListenPort}`
          );
        }
      }
    });

    const lines = Array.from(mappings.entries())
      .map(([h, t]) => `      - "${h}:${t}"`)
      .join('\n');
    return {
      snippet: lines
        ? `services:\n  your-app:\n    extra_hosts:\n${lines}`
        : '',
      loopbackSkipped,
      nonStandardPorts: Array.from(nonStandardPorts),
    };
  }, [proxies, gatewayAddress, gatewayPort, httpsPort]);

  function addRule() {
    const preferred =
      kindFilter !== 'all' && (hostMode || kindFilter === 'http_shared')
        ? kindFilter
        : undefined;
    if (search) setSearch('');
    if (!preferred && kindFilter !== 'all') setKindFilter('all');
    seqRef.current += 1;
    const newKey = `px-row-${seqRef.current}`;
    setRowKeys((prev) => {
      const aligned = proxies.map((_, idx) => prev[idx] ?? `px-slot-${idx}`);
      return [...aligned, newKey];
    });
    onChange([...proxies, makeDefaultProxy(hostMode, proxies, preferred)]);
  }

  function removeRule(index: number) {
    setRowKeys((prev) => {
      const aligned = proxies.map((_, idx) => prev[idx] ?? `px-slot-${idx}`);
      return aligned.filter((_, idx) => idx !== index);
    });
    onChange(proxies.filter((_, idx) => idx !== index));
  }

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
          onClick={addRule}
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

      {proxies.length > 0 && visible.length === 0 && (
        <div className={styles.bar}>
          <span>No proxy rules match the current filter.</span>
          <button
            type="button"
            onClick={() => {
              setKindFilter('all');
              setSearch('');
            }}
          >
            Clear filters
          </button>
        </div>
      )}

      {visible.map(({ rule: p, index: i }) => {
        const isHTTP =
          p.Kind === 'http_shared' || p.Kind === 'http_dedicated';
        const key = proxyRuleKey(p);
        const stats = !edited && !p.Disabled ? health?.[key] : undefined;
        const checkedPool = allPrimaryChecked(p);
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
          <details key={rowKeys[i] ?? `px-slot-${i}`} open={edited}>
            <summary>
              <span className={styles.kindTag}>{KIND_LABELS[p.Kind]}</span>
              {p.Name ? `${p.Name} · ` : ''}
              {describeInbound(p, gatewayAddress, gatewayPort)} →{' '}
              {describeOutbound(p)}
              {p.Disabled ? (
                <span className={styles.offline}>Disabled</span>
              ) : stats ? (
                checkedPool ? (
                  <span
                    className={
                      stats.Healthy ? styles.healthy : styles.offline
                    }
                  >
                    {stats.Healthy === 0
                      ? 'Degraded'
                      : `${stats.Healthy} healthy`}{' '}
                    · {stats.Sessions} active · {stats.Total} total
                    {isHTTP
                      ? ` · ${stats.Errors} HTTP 5xx`
                      : stats.Errors > 0
                        ? ` · ${stats.Errors} errors`
                        : ''}
                  </span>
                ) : (
                  <span className={styles.healthy}>
                    Active (no probe) · {stats.Sessions} active · {stats.Total}{' '}
                    total
                    {isHTTP ? ` · ${stats.Errors} HTTP 5xx` : ''}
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
                      patch(
                        switchKind(p, e.target.value as ProxyKind, httpsPort)
                      )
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
                        step={1}
                        placeholder={p.Kind === 'tls_sni' ? '443' : '8090'}
                        value={p.ListenPort ? p.ListenPort : ''}
                        onChange={(e) =>
                          patch({ ListenPort: parseIntInput(e.target.value) })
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
                        ? p.Certificate
                          ? 'Inbound hostname (required for TLS)'
                          : 'Inbound hostname (blank = any)'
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
                        value={p.Path ?? '/'}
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
                        disabled={
                          p.Kind === 'http_shared' &&
                          !httpsPort &&
                          !p.Certificate
                        }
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
                          <option
                            key={c.ID}
                            value={c.ID}
                            disabled={p.Kind === 'http_shared' && !httpsPort}
                          >
                            {c.Name} · {c.Names.join(', ')} ·{' '}
                            {c.ID.slice(0, 12)}
                          </option>
                        ))}
                      </select>
                    </label>
                  </>
                )}
              </div>

              {isHTTP && p.Kind === 'http_shared' && !httpsPort && (
                <small>
                  Set an HTTPS host port during gateway setup or maintenance to
                  enable TLS on shared HTTP rules.
                </small>
              )}
              {cert && (
                <p role={cert.Expiring || cert.Expired ? 'alert' : undefined}>
                  Certificate {cert.Expired ? 'expired' : 'expires'}{' '}
                  {new Date(cert.Expires * 1000).toLocaleDateString()}.
                </p>
              )}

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
                        step={1}
                        placeholder="443"
                        value={t.Port ? t.Port : ''}
                        onChange={(e) =>
                          patchTarget(ti, {
                            Port: parseIntInput(e.target.value) ?? 0,
                          })
                        }
                      />
                    </label>
                    <label>
                      Weight
                      <input
                        type="number"
                        min={1}
                        max={256}
                        step={1}
                        placeholder="100"
                        value={t.Weight ? t.Weight : ''}
                        onChange={(e) =>
                          patchTarget(ti, {
                            Weight: parseIntInput(e.target.value),
                          })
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
                            <option value="required">
                              Required (CA + hostname)
                            </option>
                            <option value="none">None (self-signed)</option>
                          </select>
                        </label>
                        <label>
                          Upstream SNI
                          <input
                            type="text"
                            placeholder="Required for IP + verify; else target domain"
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
                                SNI: e.target.checked ? t.SNI || '' : '',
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
                      step={1}
                      placeholder="5"
                      value={p.ConnectTimeout ? p.ConnectTimeout : ''}
                      onChange={(e) =>
                        patch({ ConnectTimeout: parseIntInput(e.target.value) })
                      }
                    />
                  </label>
                  <label>
                    Server timeout (s)
                    <input
                      type="number"
                      min={1}
                      max={3600}
                      step={1}
                      placeholder="30"
                      value={p.Timeout ? p.Timeout : ''}
                      onChange={(e) =>
                        patch({ Timeout: parseIntInput(e.target.value) })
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
                          step={1}
                          placeholder="0"
                          value={p.Limit ?? ''}
                          onChange={(e) =>
                            patch({ Limit: parseIntInput(e.target.value) ?? 0 })
                          }
                        />
                      </label>
                      <label>
                        Window (s)
                        <input
                          type="number"
                          min={1}
                          max={3600}
                          step={1}
                          placeholder="10"
                          value={p.Window ? p.Window : ''}
                          onChange={(e) =>
                            patch({ Window: parseIntInput(e.target.value) })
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
                    Write JSON access logs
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
                  onClick={() => removeRule(i)}
                >
                  Remove proxy rule
                </button>
              </div>
            </fieldset>
          </details>
        );
      })}

      {(extraHostsInfo.snippet ||
        extraHostsInfo.loopbackSkipped.length > 0) && (
        <div className={styles.snippet}>
          <div className={styles.bar}>
            <strong>
              Internal Docker container snippet (Container A → HAProxy → real
              outbound domain)
            </strong>
            {extraHostsInfo.snippet && (
              <CopyButton
                copyText={extraHostsInfo.snippet}
                data-cy="copy-extra-hosts"
              >
                Copy snippet
              </CopyButton>
            )}
          </div>
          {extraHostsInfo.snippet && (
            <>
              <small>
                Add this block to internal containers so calls to these domains
                go to HAProxy, which resolves the real IP via external_dns and
                forwards outbound.
              </small>
              <pre>{extraHostsInfo.snippet}</pre>
            </>
          )}
          {extraHostsInfo.nonStandardPorts.length > 0 && (
            <p role="alert">
              <code>extra_hosts</code> maps DNS only (not ports). Callers must
              include the listener port:{' '}
              <code>{extraHostsInfo.nonStandardPorts.join(', ')}</code>.
            </p>
          )}
          {extraHostsInfo.loopbackSkipped.length > 0 && (
            <p role="alert">
              Omitted from <code>extra_hosts</code> because listener is bound to
              loopback (<code>127.0.0.1</code>):{' '}
              <code>{extraHostsInfo.loopbackSkipped.join(', ')}</code>. Bind on{' '}
              <code>0.0.0.0</code> or a private LAN IP so bridge containers can
              reach HAProxy.
            </p>
          )}
        </div>
      )}
    </section>
  );
}
