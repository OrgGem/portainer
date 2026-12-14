import type { Route, Source, Certificate } from './TrafficView';
import styles from './Traffic.module.css';

export function RoutePolicy({
  route,
  certificates,
  httpsPort,
  sources,
  patch,
}: {
  route: Route;
  certificates: Certificate[];
  httpsPort: number;
  sources: Source[];
  patch: (change: Partial<Route>) => void;
}) {
  const current = sources.find((s) => s.ID === route.Source);
  const peers = sources.filter(
    (s) => s.StackID === current?.StackID && s.ID !== route.Source
  );
  const selected = peers.find((s) => s.ID === route.Canary);
  const cert = certificates.find((c) => c.ID === route.Certificate);
  const pc = route.CanaryPercent || 0;
  return (
    <div className={styles.policy}>
      <h5>HTTPS and access</h5>
      <div className={styles.grid}>
        <label>
          TLS certificate
          <select
            disabled={!httpsPort}
            value={route.Certificate || ''}
            onChange={(e) =>
              patch({ Certificate: e.target.value, Redirect: !!e.target.value })
            }
          >
            <option value="">HTTP only</option>
            {route.Certificate && !cert && (
              <option value={route.Certificate}>Bundle unavailable</option>
            )}
            {certificates.map((c) => (
              <option key={c.ID} value={c.ID}>
                {c.Name} · {c.Names.join(', ')} · {c.ID.slice(0, 12)}
              </option>
            ))}
          </select>
        </label>
        <label>
          Required header
          <select
            value={route.Header || ''}
            onChange={(e) => patch({ Header: e.target.value, HeaderValue: '' })}
          >
            <option value="">None</option>
            {['X-Environment', 'X-API-Version', 'X-Region', 'Content-Type'].map(
              (name) => (
                <option key={name}>{name}</option>
              )
            )}
          </select>
        </label>
        {route.Header && (
          <label>
            Exact header value
            <input
              value={route.HeaderValue || ''}
              onChange={(e) => patch({ HeaderValue: e.target.value })}
            />
          </label>
        )}
      </div>
      {!httpsPort && (
        <small>
          Set an HTTPS host port during gateway installation or image
          maintenance to enable TLS.
        </small>
      )}
      {!!httpsPort && !certificates.length && (
        <p>
          Ask the server operator to provision a PEM bundle for this
          environment.
        </p>
      )}
      {cert && (
        <p role={cert.Expiring ? 'alert' : undefined}>
          Certificate {cert.Expired ? 'expired' : 'expires'}{' '}
          {new Date(cert.Expires * 1000).toLocaleDateString()}. The same
          certificate and redirect setting must cover all paths on this
          hostname.
        </p>
      )}
      <div className={styles.actions}>
        {route.Certificate && (
          <label>
            <input
              type="checkbox"
              checked={!!route.Redirect}
              onChange={(e) => patch({ Redirect: e.target.checked })}
            />{' '}
            Redirect HTTP to HTTPS
          </label>
        )}
        <label>
          <input
            type="checkbox"
            checked={!!route.AccessLog}
            onChange={(e) => patch({ AccessLog: e.target.checked })}
          />{' '}
          Write JSON access logs
        </label>
        <label>
          <input
            type="checkbox"
            checked={!!route.Maintenance}
            onChange={(e) => patch({ Maintenance: e.target.checked })}
          />{' '}
          Maintenance (503)
        </label>
      </div>
      <small>
        Access logs contain the direct client IP and path. Query strings and
        request headers are omitted.
      </small>
      <h5>Traffic split</h5>
      <div className={styles.grid}>
        <label>
          Canary service
          <select
            value={route.Canary || ''}
            onChange={(e) =>
              patch({
                Canary: e.target.value,
                CanaryPercent: e.target.value ? 10 : 0,
                CanaryPort: e.target.value ? route.Port : 0,
              })
            }
          >
            <option value="">No canary</option>
            {route.Canary && !selected && (
              <option value={route.Canary}>Unavailable</option>
            )}
            {peers.map((s) => (
              <option key={s.ID} value={s.ID}>
                {s.Service}
              </option>
            ))}
          </select>
        </label>
        {route.Canary && (
          <>
            <label>
              Canary target port
              <input
                type="number"
                min={1}
                max={65535}
                value={route.CanaryPort}
                onChange={(e) => patch({ CanaryPort: Number(e.target.value) })}
              />
            </label>
            <label>
              Canary requests (%)
              <input
                type="number"
                min={0}
                max={100}
                value={pc}
                onChange={(e) =>
                  patch({ CanaryPercent: Number(e.target.value) })
                }
              />
            </label>
          </>
        )}
      </div>
      {route.Canary && (
        <>
          <div className={styles.bar}>
            <strong>
              {100 - pc}% primary · {pc}% canary
            </strong>
            <button type="button" onClick={() => patch({ CanaryPercent: 0 })}>
              Drain canary
            </button>
            <button type="button" onClick={() => patch({ CanaryPercent: 100 })}>
              Drain primary
            </button>
          </div>
          <small>
            Applies to new requests after reload. Existing requests can finish.
            Verify backend health before switching.
          </small>
          {!selected?.Ready && (
            <div role="alert">
              Canary needs a running service and ingress alias.
              <pre>{selected?.Compose}</pre>
            </div>
          )}
          {selected?.Published && (
            <p role="alert">
              A published canary port can bypass gateway policies.
            </p>
          )}
        </>
      )}
    </div>
  );
}
