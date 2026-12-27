import { useState } from 'react';

import { Button } from '@@/buttons';

import { RoleManagement } from './RoleManagement';
import {
  AccessData,
  AccessRole,
  Domain,
  PanelProps,
  Target,
  domainName,
} from './access';
import {
  featureLabel,
  normalizeTarget,
  targetKey,
  togglePermission,
} from './permissions';
import { ResourceLimits, ResourcePicker, validTarget } from './ResourcePicker';
import styles from './AccessCenter.module.css';

interface Props extends PanelProps {
  focusId: number;
  select(id: number): void;
  initialTarget?: Target;
}

const emptyRole: AccessRole = {
  ID: 0,
  Version: 0,
  Name: '',
  Description: '',
  Enabled: true,
  Permissions: ['environment.view'],
  Scope: 'none',
  Resources: [],
};

export function RolePermissions({
  data,
  domains,
  focusId,
  select,
  initialTarget,
  review,
}: Props) {
  const domain =
    domains.find((d) => d.Endpoints.includes(focusId) || d.ID === focusId) ||
    domains[0];
  const [legacy, setLegacy] = useState(false);
  return (
    <div className={styles.stack}>
      <div className={styles.bar}>
        <div className={styles.row}>
          <label htmlFor="role-host">Edit roles on</label>
          <select
            id="role-host"
            className="form-control"
            value={domain?.ID || ''}
            onChange={(e) => {
              select(Number(e.target.value));
              setLegacy(false);
            }}
          >
            {domains.map((d) => (
              <option key={d.ID} value={d.ID}>
                {domainName(data, d)}
              </option>
            ))}
          </select>
          <span className={styles.pill}>{domain?.Mode}</span>
        </div>
        {domain?.Mode !== 'enforced' && (
          <Button
            color="default"
            data-cy="roles-legacy"
            onClick={() => setLegacy(!legacy)}
          >
            {legacy ? 'Back to group roles' : 'Legacy role settings'}
          </Button>
        )}
      </div>
      {legacy && domain?.Mode !== 'enforced' ? (
        <RoleManagement />
      ) : (
        domain && (
          <Editor
            key={domain.ID}
            data={data}
            domain={domain}
            review={review}
            initialTarget={initialTarget}
          />
        )
      )}
    </div>
  );
}

interface EditorProps {
  data: AccessData;
  domain: Domain;
  review: Props['review'];
  initialTarget?: Target;
}

function Editor({ data, domain, review, initialTarget }: EditorProps) {
  const roles = domain.Roles || [];
  const [draft, setDraft] = useState<AccessRole>();
  const [search, setSearch] = useState('');
  const [target, setTarget] = useState<Target>(
    initialTarget && domain.Endpoints.includes(initialTarget.EndpointID || 0)
      ? normalizeTarget(initialTarget)
      : { Kind: 'stack', ID: '' }
  );
  const existing = roles.find((r) => r.ID === draft?.ID);
  const matrix = roles.map((r) => (draft?.ID === r.ID ? draft : r));
  if (draft && !draft.ID) matrix.push(draft);
  const features = data.Features.filter(
    (f) =>
      !f.AdminOnly &&
      featureLabel(f).toLowerCase().includes(search.toLowerCase().trim())
  );
  const EndpointID = domain.ID;
  const host = domainName(data, domain);
  const assigned = data.Teams.filter(
    (t) => domain.Assignments?.[t.ID] === draft?.ID && draft?.ID
  );
  const affected = data.Users.filter(
    (u) => draft?.ID && data.Decisions?.[domain.ID]?.[u.ID]?.RoleID === draft.ID
  );
  const resources = draft?.Resources || [];
  const canAdd =
    validTarget(target) &&
    !resources.some((r) => targetKey(r) === targetKey(target));
  const aliases = data.Environments.filter(
    (e) => e.DomainID === domain.ID && !domain.Endpoints.includes(e.ID)
  );
  const changes = data.Features.filter(
    (f) =>
      !!existing?.Permissions.includes(f.ID) !==
      !!draft?.Permissions.includes(f.ID)
  );
  const invalid =
    !draft?.Name.trim() ||
    roles.some(
      (r) =>
        r.ID !== draft.ID &&
        r.Name.toLowerCase() === draft.Name.toLowerCase().trim()
    );

  return (
    <div className={styles.layout}>
      <div className={styles.stack}>
        <section className={styles.panel}>
          <div className={styles.bar}>
            <div>
              <h3>Roles &amp; permissions</h3>
              <small>
                Roles belong to {host}. Choose a role or a permission to edit.
              </small>
            </div>
            <Button
              data-cy="access-new-role"
              disabled={!!draft}
              onClick={() => setDraft(emptyRole)}
            >
              Create role
            </Button>
          </div>
          <div className={styles.row}>
            <select
              className="form-control"
              aria-label="Start from template"
              disabled={!!draft}
              value=""
              onChange={(e) => {
                const role = data.Templates.find(
                  (t) => t.Name === e.target.value
                );
                if (role) setDraft({ ...role, Version: 0, ID: 0 });
              }}
            >
              <option value="">Start from template</option>
              {data.Templates.map((t) => (
                <option key={t.Name} value={t.Name}>
                  {t.Name}
                </option>
              ))}
            </select>
            <select
              className="form-control"
              aria-label="Copy role"
              disabled={!!draft}
              value=""
              onChange={(e) => {
                const [id, rid] = e.target.value.split('/').map(Number);
                const role = data.Domains.find((d) => d.ID === id)?.Roles?.find(
                  (r) => r.ID === rid
                );
                if (role)
                  setDraft({
                    ...role,
                    Name: role.Name + ' copy',
                    Version: 0,
                    ID: 0,
                    ...(id === domain.ID
                      ? {}
                      : { Scope: 'none', Resources: [] }),
                  });
              }}
            >
              <option value="">Copy a role</option>
              {data.Domains.map((d) => (
                <optgroup key={d.ID} label={domainName(data, d)}>
                  {d.Roles?.map((r) => (
                    <option key={r.ID} value={d.ID + '/' + r.ID}>
                      {r.Name}
                    </option>
                  ))}
                </optgroup>
              ))}
            </select>
            <input
              type="search"
              className="form-control"
              placeholder="Find permissions…"
              aria-label="Find permissions"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </div>
          {!matrix.length ? (
            <p className={styles.note}>
              Start from a template or create a role. Templates are copied once.
              Copying across hosts resets resource access.
            </p>
          ) : (
            <div className={styles.scroll}>
              <table aria-label="Permissions by role">
                <thead>
                  <tr>
                    <th>Feature</th>
                    {matrix.map((r) => (
                      <th key={r.ID}>
                        <button
                          type="button"
                          data-cy={'access-edit-' + r.ID}
                          className={styles.cell}
                          disabled={!!draft && r !== draft}
                          aria-pressed={r === draft}
                          onClick={() => setDraft(r)}
                        >
                          <span
                            className={styles.pill}
                            data-color={1 + (r.ID % 3)}
                          >
                            {r.Name || 'New role'}
                          </span>
                          <small>{r.Enabled ? r.Scope : 'Disabled'}</small>
                        </button>
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {features.map((f) => (
                    <tr key={f.ID}>
                      <th scope="row" title={f.ID}>
                        {featureLabel(f)}
                        {!!f.Requires?.some(
                          (id) => id !== 'environment.view'
                        ) && (
                          <small>
                            Requires{' '}
                            {f.Requires.filter(
                              (id) => id !== 'environment.view'
                            ).join(', ')}
                          </small>
                        )}
                      </th>
                      {matrix.map((r) => (
                        <td key={r.ID}>
                          <input
                            type="checkbox"
                            aria-label={
                              featureLabel(f) + ' for ' + (r.Name || 'new role')
                            }
                            checked={r.Permissions.includes(f.ID)}
                            disabled={
                              f.ID === 'environment.view' ||
                              (!!draft && r !== draft)
                            }
                            onChange={(e) => {
                              const Permissions = togglePermission(
                                data.Features,
                                r.Permissions,
                                f.ID,
                                e.target.checked
                              );
                              setDraft({
                                ...r,
                                Permissions,
                                Resources:
                                  r.Resources?.map((t) => ({
                                    ...t,
                                    Permissions:
                                      t.Permissions?.filter((p) =>
                                        Permissions.includes(p)
                                      ) ?? null,
                                  })) || [],
                              });
                            }}
                          />
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          <span className={styles.muted}>
            Environment view is required. Turning on an action also selects its
            prerequisites. Removing a prerequisite removes dependent actions.
          </span>
          <details>
            <summary>Reserved for Portainer administrators</summary>
            <div className={styles.row}>
              {data.Features.filter((f) => f.AdminOnly).map((f) => (
                <span className={styles.pill} key={f.ID}>
                  {featureLabel(f)}
                </span>
              ))}
            </div>
          </details>
        </section>
        <section className={styles.panel}>
          <h3>Environment migration</h3>
          <p>
            All linked connections to this Docker host switch together.
            Comparison keeps legacy permissions active. Enforcement uses the
            group assignments and role scopes above.
          </p>
          <p className={styles.warning}>
            Automatic rollback is blocked if grants, group memberships, linked
            connections or roles change after enforcement.
          </p>
          {!!aliases.length && (
            <p className={styles.warning}>
              Review new connections before continuing ·{' '}
              {aliases.map((e) => e.Name).join(', ')}
            </p>
          )}
          <div className={styles.row}>
            {aliases.length ? (
              <Button
                disabled={!!draft}
                data-cy="access-link"
                onClick={() =>
                  review(
                    { Action: 'link', EndpointID },
                    'Link new connections to ' + host
                  )
                }
              >
                Review connections
              </Button>
            ) : domain.Mode === 'legacy' ? (
              <Button
                disabled={!!draft}
                data-cy="access-compare"
                onClick={() =>
                  review(
                    { Action: 'compare', EndpointID },
                    'Compare access on ' + host
                  )
                }
              >
                Start comparison
              </Button>
            ) : domain.Mode === 'comparison' ? (
              <>
                <Button
                  color="dangerlight"
                  data-cy="access-discard"
                  disabled={!!draft}
                  onClick={() =>
                    review(
                      { Action: 'discard', EndpointID },
                      'Delete draft roles, assignments and selections on ' +
                        host
                    )
                  }
                >
                  Discard comparison
                </Button>
                <Button
                  disabled={!!draft}
                  data-cy="access-enforce"
                  onClick={() =>
                    review(
                      { Action: 'enforce', EndpointID },
                      'Enforce group roles on ' + host
                    )
                  }
                >
                  Preview enforcement
                </Button>
              </>
            ) : (
              <Button
                disabled={!!draft}
                color="dangerlight"
                data-cy="access-rollback"
                onClick={() =>
                  review(
                    { Action: 'rollback', EndpointID },
                    'Restore legacy access on ' + host
                  )
                }
              >
                Preview rollback
              </Button>
            )}
          </div>
        </section>
      </div>

      <aside className={styles.aside}>
        <div className={styles.kicker}>Scope of change</div>
        <h3>{host}</h3>
        {!draft ? (
          <p>
            Changes apply to all users with that role in this environment,
            including future members.
          </p>
        ) : (
          <>
            <label>
              Role name
              <input
                className="form-control"
                value={draft.Name}
                maxLength={128}
                onChange={(e) => setDraft({ ...draft, Name: e.target.value })}
              />
            </label>
            {invalid && <small>Enter a unique role name.</small>}
            <label>
              Description
              <textarea
                className="form-control"
                maxLength={1024}
                value={draft.Description}
                onChange={(e) =>
                  setDraft({ ...draft, Description: e.target.value })
                }
              />
            </label>
            <label className={styles.row}>
              <input
                type="checkbox"
                checked={draft.Enabled}
                onChange={(e) =>
                  setDraft({ ...draft, Enabled: e.target.checked })
                }
              />
              Role enabled
            </label>
            <label>
              Resource scope
              <select
                className="form-control"
                value={draft.Scope}
                onChange={(e) =>
                  setDraft({
                    ...draft,
                    Scope: e.target.value as AccessRole['Scope'],
                    Resources: e.target.value === 'none' ? [] : draft.Resources,
                  })
                }
              >
                <option value="none">No workload access</option>
                <option value="selected">Selected resources only</option>
                <option value="all">All eligible resources</option>
              </select>
            </label>
            {draft.Scope !== 'none' && (
              <>
                <small>
                  Specific rules override broader ones. A container rule takes
                  precedence over its service and stack. Resource limits can
                  only narrow role permissions.
                </small>
                {draft.Scope === 'selected' && !resources.length && (
                  <p className={styles.warning}>
                    No resources selected. This role currently grants no
                    workload access.
                  </p>
                )}
                <ResourceLimits
                  data={data}
                  role={draft}
                  replace={(Resources) => setDraft({ ...draft, Resources })}
                />
                <ResourcePicker
                  data={data}
                  domain={domain}
                  value={target}
                  onChange={setTarget}
                />
                <Button
                  data-cy="role-resource-add"
                  disabled={!canAdd}
                  color="default"
                  onClick={() =>
                    setDraft({ ...draft, Resources: [...resources, target] })
                  }
                >
                  Add resource
                </Button>
              </>
            )}
            <div className={styles.divider}>
              <strong>Groups</strong> ·{' '}
              {assigned.map((t) => t.Name).join(', ') || 'None'}
              <small>
                Affected users ·{' '}
                {affected.map((u) => u.Name).join(', ') || 'None'}
              </small>
              {changes.map((f) => (
                <small key={f.ID}>
                  {draft.Permissions.includes(f.ID) ? 'Add' : 'Remove'} ·{' '}
                  {featureLabel(f)}
                </small>
              ))}
            </div>
            <div className={styles.row}>
              <Button
                color="default"
                data-cy="access-discard-role"
                onClick={() => setDraft(undefined)}
              >
                Discard
              </Button>
              <Button
                data-cy="access-save-role"
                disabled={invalid || draft === existing}
                onClick={() =>
                  review(
                    {
                      Action: draft.ID ? 'role.update' : 'role.create',
                      EndpointID,
                      Role: draft,
                    },
                    (draft.ID ? 'Update ' : 'Create ') +
                      draft.Name +
                      ' on ' +
                      host
                  )
                }
              >
                Review changes
              </Button>
            </div>
            {existing && (
              <div>
                <Button
                  data-cy="access-delete-role"
                  color="dangerlight"
                  disabled={!!assigned.length}
                  onClick={() =>
                    review(
                      {
                        Action: 'role.delete',
                        EndpointID,
                        RoleID: existing.ID,
                      },
                      'Delete ' + existing.Name + ' from ' + host
                    )
                  }
                >
                  Delete role
                </Button>
                {!!assigned.length && (
                  <small>
                    Remove group assignments before deleting this role.
                  </small>
                )}
              </div>
            )}
          </>
        )}
      </aside>
    </div>
  );
}
