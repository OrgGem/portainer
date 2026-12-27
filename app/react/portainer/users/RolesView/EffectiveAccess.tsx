import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';

import { Button } from '@@/buttons';

import { EffectiveAccessViewer } from './AccessViewer/EffectiveAccessViewer';
import {
  AccessData,
  Check,
  Domain,
  PanelProps,
  Target,
  domainName,
  nameOf,
  postAccess,
  sources,
} from './access';
import { featureLabel, normalizeTarget, targetName } from './permissions';
import { ResourcePicker, validTarget } from './ResourcePicker';
import styles from './AccessCenter.module.css';

interface Props extends PanelProps {
  initialUser: number;
  initialTarget?: Target;
}

export function EffectiveAccess({
  data,
  domains,
  review,
  initialUser,
  initialTarget,
}: Props) {
  const [userId, setUserId] = useState(initialUser);
  const [environment, setEnvironment] = useState(0);
  const [search, setSearch] = useState('');
  const [pending, setPending] = useState(false);
  const [legacy, setLegacy] = useState(false);
  const users = data.Users.filter(
    (u) =>
      u.Name.toLowerCase().includes(search.trim().toLowerCase()) &&
      (!pending ||
        domains.some(
          (d) => data.Decisions?.[d.ID]?.[u.ID]?.Status === 'blocked'
        ))
  );
  const user =
    users.find((u) => u.ID === userId) ||
    users.find((u) => !u.Admin) ||
    users[0];
  const domain = domains.find((d) => d.ID === environment) || domains[0];
  const decision = domain && user && data.Decisions?.[domain.ID]?.[user.ID];
  const role = domain?.Roles?.find((r) => r.ID === decision?.RoleID);
  const groups = domain && user ? sources(data, domain, user.ID) : [];
  const legacyVisible =
    user &&
    domain &&
    (domain.Mode === 'legacy' || (legacy && domain.Mode === 'comparison'));
  return (
    <div className={styles.layout}>
      <div className={styles.stack}>
        <section className={styles.panel}>
          <div className={styles.bar}>
            <div>
              <h3>Effective access</h3>
              <small>
                Select a cell to inspect its sources and actions. Comparison
                columns show proposed roles.
              </small>
            </div>
            <input
              type="search"
              className="form-control"
              placeholder="Find users…"
              aria-label="Find users"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </div>
          <label className={styles.row}>
            <input
              type="checkbox"
              checked={pending}
              onChange={(e) => setPending(e.target.checked)}
            />
            Only users needing review
          </label>
          {!users.length ? (
            <p>No matching users</p>
          ) : (
            <div className={styles.scroll}>
              <table aria-label="Roles by user">
                <thead>
                  <tr>
                    <th>User</th>
                    {domains.map((d) => (
                      <th key={d.ID}>
                        {domainName(data, d)}
                        <small>{d.Mode}</small>
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {users.map((u) => (
                    <tr key={u.ID}>
                      <th scope="row">{u.Name}</th>
                      {domains.map((d) => {
                        const resolved = data.Decisions?.[d.ID]?.[u.ID];
                        const granted = resolved?.Status === 'allowed';
                        const label = u.Admin
                          ? 'Portainer administrator'
                          : d.Mode === 'legacy'
                            ? 'Legacy access'
                            : granted
                              ? resolved.RoleName
                              : resolved?.Status === 'blocked'
                                ? 'Needs review'
                                : 'No access';
                        return (
                          <td key={d.ID}>
                            <button
                              data-cy={'access-user-' + u.ID + '-' + d.ID}
                              type="button"
                              aria-label={
                                u.Name +
                                ' in ' +
                                domainName(data, d) +
                                ' · ' +
                                label
                              }
                              className={styles.cell}
                              aria-pressed={
                                u.ID === user?.ID && d.ID === domain?.ID
                              }
                              onClick={() => {
                                setUserId(u.ID);
                                setEnvironment(d.ID);
                                setLegacy(false);
                              }}
                            >
                              <span
                                className={styles.pill}
                                data-color={
                                  granted ? 1 + (resolved.RoleID % 3) : 0
                                }
                              >
                                {label}
                              </span>
                              {resolved && (
                                <small>
                                  {resolved.Sources?.map((id) =>
                                    nameOf(data.Teams, id)
                                  ).join(' + ')}{' '}
                                  · {resolved.Reason}
                                </small>
                              )}
                            </button>
                          </td>
                        );
                      })}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
        {legacyVisible && (
          <section className={styles.panel}>
            <h3>Saved legacy grants · {user.Name}</h3>
            <EffectiveAccessViewer
              userId={user.ID}
              environmentIds={domain.Endpoints}
            />
          </section>
        )}
      </div>
      {domain && user && (
        <aside className={styles.aside}>
          <div className={styles.kicker}>
            {domainName(data, domain)} · {domain.Mode}
          </div>
          <h3>{user.Name}</h3>
          {user.Admin ? (
            <p>Portainer administrator · Full access to every environment</p>
          ) : domain.Mode === 'legacy' ? (
            <p>See saved legacy grants for current access.</p>
          ) : (
            <>
              {domain.Mode === 'comparison' && (
                <div className={styles.note}>
                  This is the proposed access. Legacy grants are still active.
                  <Button
                    data-cy="effective-legacy"
                    color="link"
                    onClick={() => setLegacy(!legacy)}
                  >
                    {legacy ? 'Hide legacy grants' : 'Show legacy grants'}
                  </Button>
                </div>
              )}
              <div className={styles.bar}>
                <strong>{role?.Name || 'No access'}</strong>
                <span className={styles.pill}>
                  {decision?.Reason || 'unassigned'}
                </span>
              </div>
              {decision?.Status === 'blocked' && (
                <div className={styles.warning}>
                  Access is blocked until you choose a valid group. Roles are
                  never combined.
                </div>
              )}
              <h4>Group sources</h4>
              {!groups.length && <span>No active group source</span>}
              {groups.map(({ team, role: grant }) => (
                <div key={team.ID} className={styles.bar}>
                  <span>
                    {team.Name}
                    <small>
                      {grant?.Name}
                      {!grant?.Enabled && ' · disabled'}
                    </small>
                  </span>
                  {decision?.SelectedTeamID === team.ID &&
                  decision.Reason === 'selected' ? (
                    <span>Selected</span>
                  ) : (
                    <Button
                      color="link"
                      data-cy={'access-source-' + team.ID}
                      disabled={!grant?.Enabled}
                      onClick={() =>
                        review(
                          {
                            Action: 'select',
                            EndpointID: domain.ID,
                            UserID: user.ID,
                            TeamID: team.ID,
                          },
                          'Select ' +
                            team.Name +
                            ' for ' +
                            user.Name +
                            ' in ' +
                            domainName(data, domain)
                        )
                      }
                    >
                      Choose source
                    </Button>
                  )}
                </div>
              ))}
              {decision?.Reason === 'selected' &&
                new Set(groups.map((g) => g.role?.ID)).size === 1 && (
                  <Button
                    color="link"
                    data-cy="access-unpin"
                    onClick={() =>
                      review(
                        {
                          Action: 'select',
                          EndpointID: domain.ID,
                          UserID: user.ID,
                          TeamID: 0,
                        },
                        'Return ' + user.Name + ' to inherited group access'
                      )
                    }
                  >
                    Use inherited access
                  </Button>
                )}
              {!!role && decision?.Status === 'allowed' && (
                <details>
                  <summary>Role permissions · {role.Scope} scope</summary>
                  {data.Features.filter((f) =>
                    role.Permissions.includes(f.ID)
                  ).map((f) => (
                    <p key={f.ID}>{featureLabel(f)}</p>
                  ))}
                  {role.Resources?.map((t) => (
                    <small key={JSON.stringify(t)}>
                      {targetName(data, t)} ·{' '}
                      {t.Permissions
                        ? t.Permissions.join(', ') || 'Deny all actions'
                        : 'Inherit role'}
                    </small>
                  ))}
                </details>
              )}
            </>
          )}
          {domain.Mode !== 'legacy' && (
            <ActionCheck
              key={domain.ID + '-' + user.ID}
              data={data}
              domain={domain}
              user={user.ID}
              initialTarget={initialTarget}
            />
          )}
        </aside>
      )}
    </div>
  );
}

function ActionCheck({
  data,
  domain,
  user,
  initialTarget,
}: {
  data: AccessData;
  domain: Domain;
  user: number;
  initialTarget?: Target;
}) {
  const initial =
    initialTarget && domain.Endpoints.includes(initialTarget.EndpointID || 0)
      ? normalizeTarget(initialTarget)
      : undefined;
  const [scope, setScope] = useState(!!initial);
  const [target, setTarget] = useState<Target>(
    initial || { Kind: 'stack', ID: '' }
  );
  const [action, setAction] = useState(
    initial
      ? initial.Kind === 'service'
        ? 'containers.view'
        : initial.Kind + 's.view'
      : 'environment.view'
  );
  const kinds = actionTargets(action);
  const payload = {
    EndpointID: domain.ID,
    UserID: user,
    Action: action,
    Target: scope ? target : undefined,
  };
  const check = useQuery({
    queryKey: ['access-check', data.Revision, payload],
    queryFn: () => postAccess<Check>('check', payload),
    enabled: false,
    cacheTime: 0,
    retry: false,
  });
  const result = check.data;
  return (
    <div className={styles.stack}>
      <h4 className={styles.divider}>Check an action</h4>
      <select
        className="form-control"
        aria-label="Action"
        value={action}
        onChange={(e) => {
          const next = e.target.value;
          const compatible = actionTargets(next);
          if (!compatible.length) setScope(false);
          else if (!compatible.includes(target.Kind))
            setTarget({ Kind: compatible[0], ID: '' });
          setAction(next);
        }}
      >
        {data.Features.map((f) => (
          <option key={f.ID} value={f.ID}>
            {featureLabel(f)}
            {f.AdminOnly ? ' (administrator)' : ''}
          </option>
        ))}
      </select>
      <label className={styles.row}>
        <input
          type="checkbox"
          checked={scope}
          disabled={!kinds.length}
          onChange={(e) => setScope(e.target.checked)}
        />
        Check a specific resource
      </label>
      {scope ? (
        <ResourcePicker
          domain={domain}
          value={target}
          data={data}
          onChange={setTarget}
          kinds={kinds}
        />
      ) : (
        <small>
          Checks the role permission only. Resource limits and runtime
          restrictions may still deny access.
        </small>
      )}
      {scope && target.Kind === 'container' && (
        <small>
          Container checks use the latest Docker snapshot. Runtime checks use
          live Docker labels.
        </small>
      )}
      <Button
        data-cy="access-check"
        disabled={check.isFetching || (scope && !validTarget(target))}
        onClick={() => check.refetch()}
      >
        Check access
      </Button>
      {check.isError && <p role="alert">{String(check.error)}</p>}
      {!check.isFetching && !check.isError && result && (
        <div role="status" className={styles.note}>
          <strong>
            {result.Mode === 'comparison' ? 'Proposed · ' : ''}
            {result.Decision.Status}
          </strong>{' '}
          · {result.Decision.Reason}
          {result.Mode === 'comparison' &&
            result.Legacy?.map((g) => (
              <small key={g.EndpointID}>
                Legacy · {nameOf(data.Environments, g.EndpointID)} ·{' '}
                {g.Role || 'No access'}
              </small>
            ))}
        </div>
      )}
    </div>
  );
}

function actionTargets(action: string): Target['Kind'][] {
  const group = action.split('.')[0];
  if (group === 'containers') return ['stack', 'service', 'container'];
  if (
    [
      'stacks',
      'git',
      'config',
      'vector',
      'archive',
      'traffic',
      'vault',
    ].includes(group)
  )
    return ['stack'];
  if (group === 'volumes') return ['volume'];
  if (group === 'networks') return ['network'];
  if (group === 'images') return ['image'];
  return [];
}
