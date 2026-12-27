import { useState } from 'react';
import { Users } from 'lucide-react';

import { Button } from '@@/buttons';
import { Link } from '@@/Link';

import {
  AccessData,
  Assignment,
  Domain,
  PanelProps,
  domainName,
  nameOf,
} from './access';
import styles from './AccessCenter.module.css';

interface Props extends PanelProps {
  teamId: number;
  selectTeam(id: number): void;
  manage(id: number): void;
}

export function GroupAccess({
  data,
  domains,
  review,
  teamId,
  selectTeam,
  manage,
}: Props) {
  const [search, setSearch] = useState('');
  const [draft, setDraft] = useState<Assignment[]>([]);
  const [member, setMember] = useState(0);
  const teams = data.Teams.filter((t) =>
    t.Name.toLowerCase().includes(search.trim().toLowerCase())
  );
  const team = teams.find((t) => t.ID === teamId) || teams[0];
  const members = data.Members.filter((m) => m.TeamID === team?.ID);
  const candidates = data.Users.filter(
    (u) => !u.Admin && !members.some((m) => m.UserID === u.ID)
  );

  return (
    <div className={styles.layout}>
      <div className={styles.stack}>
        <section className={styles.panel}>
          <div className={styles.bar}>
            <div>
              <h3>Group assignments</h3>
              <small>
                Choose a group to manage its members. Select a host to edit its
                roles.
              </small>
            </div>
            <input
              type="search"
              aria-label="Find groups"
              placeholder="Find groups…"
              className="form-control"
              value={search}
              onChange={(e) => {
                setSearch(e.target.value);
                setMember(0);
              }}
            />
          </div>
          {!!teams.length && (
            <div className={styles.scroll}>
              <table aria-label="Group assignments">
                <thead>
                  <tr>
                    <th>Group</th>
                    {domains.map((d) => (
                      <th key={d.ID}>
                        <button
                          className={styles.cell}
                          type="button"
                          data-cy={'access-domain-' + d.ID}
                          onClick={() => manage(d.ID)}
                          disabled={!!draft.length}
                        >
                          {domainName(data, d)}
                          <small>{d.Mode}</small>
                        </button>
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {teams.map((t) => {
                    const count = data.Members.filter(
                      (m) => m.TeamID === t.ID
                    ).length;
                    return (
                      <tr
                        key={t.ID}
                        className={
                          team?.ID === t.ID ? styles.active : undefined
                        }
                      >
                        <th scope="row">
                          <button
                            type="button"
                            className={styles.cell}
                            data-cy={'access-team-' + t.ID}
                            onClick={() => {
                              selectTeam(t.ID);
                              setMember(0);
                            }}
                          >
                            <span className={styles.row}>
                              <Users size={16} />
                              {t.Name}
                            </span>
                            <small>
                              {count} {count === 1 ? 'member' : 'members'}
                            </small>
                          </button>
                        </th>
                        {domains.map((d) => {
                          const pending = draft.find(
                            (a) => a.TeamID === t.ID && a.EndpointID === d.ID
                          );
                          const assigned = d.Assignments?.[t.ID] || 0;
                          const roleId = pending?.RoleID ?? assigned;
                          return (
                            <td key={d.ID}>
                              {d.Roles?.length ? (
                                <select
                                  aria-label={
                                    t.Name + ' in ' + domainName(data, d)
                                  }
                                  className={styles.pill}
                                  data-color={roleId ? 1 + (roleId % 3) : 0}
                                  value={roleId}
                                  onChange={(e) => {
                                    selectTeam(t.ID);
                                    setMember(0);
                                    const remaining = draft.filter(
                                      (a) => a !== pending
                                    );
                                    const RoleID = Number(e.target.value);
                                    setDraft(
                                      RoleID === assigned
                                        ? remaining
                                        : [
                                            ...remaining,
                                            {
                                              TeamID: t.ID,
                                              EndpointID: d.ID,
                                              RoleID,
                                            },
                                          ]
                                    );
                                  }}
                                >
                                  <option value={0}>— None</option>
                                  {d.Roles.map((r) => (
                                    <option
                                      key={r.ID}
                                      value={r.ID}
                                      disabled={!r.Enabled}
                                    >
                                      {r.Name}
                                      {!r.Enabled ? ' (disabled)' : ''}
                                    </option>
                                  ))}
                                  {!!roleId &&
                                    !d.Roles.some((r) => r.ID === roleId) && (
                                      <option disabled value={roleId}>
                                        Missing role
                                      </option>
                                    )}
                                </select>
                              ) : (
                                <Button
                                  data-cy={'setup-' + d.ID + '-' + t.ID}
                                  color="link"
                                  onClick={() => manage(d.ID)}
                                  disabled={!!draft.length}
                                >
                                  Set up roles
                                </Button>
                              )}
                              {pending && <small>Unsaved</small>}
                            </td>
                          );
                        })}
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
          {!teams.length && (
            <p>
              {search
                ? 'No matching groups.'
                : 'Create a team before assigning roles.'}
            </p>
          )}
          <div className={styles.bar}>
            <span className={styles.muted}>
              None removes only this group’s grant. Other groups may still grant
              access.
            </span>
            <Link to="portainer.teams" data-cy="access-teams">
              Manage teams
            </Link>
          </div>
        </section>

        {team && (
          <section className={styles.panel}>
            <div className={styles.bar}>
              <h3>{team.Name} members</h3>
              <div className={styles.row}>
                <select
                  className="form-control"
                  aria-label="User to add"
                  value={member}
                  disabled={!!draft.length}
                  onChange={(e) => setMember(Number(e.target.value))}
                >
                  <option value={0}>Select user</option>
                  {candidates.map((u) => (
                    <option key={u.ID} value={u.ID}>
                      {u.Name}
                    </option>
                  ))}
                </select>
                <Button
                  data-cy="access-add-member"
                  disabled={
                    !candidates.some((c) => c.ID === member) || !!draft.length
                  }
                  onClick={() => memberChange('member.add', team.ID, member)}
                >
                  Add member
                </Button>
              </div>
            </div>
            <div className={styles.row}>
              {!members.length && (
                <span className={styles.muted}>No members yet</span>
              )}
              {members.map((m) => {
                const external = data.External?.some(
                  (e) => e.TeamID === m.TeamID && e.UserID === m.UserID
                );
                const user = nameOf(data.Users, m.UserID);
                return (
                  <span key={m.UserID} className={styles.pill}>
                    {user}
                    {external && ' · Synced'}
                    <Button
                      color="link"
                      size="xsmall"
                      aria-label={'Remove ' + user}
                      data-cy={'access-remove-' + m.UserID}
                      disabled={!!draft.length}
                      onClick={() =>
                        memberChange('member.remove', team.ID, m.UserID)
                      }
                    >
                      ×
                    </Button>
                  </span>
                );
              })}
            </div>
            <span className={styles.muted}>
              Membership applies to this team everywhere, including legacy
              grants and other shared resources.
            </span>
          </section>
        )}
        {!!data.Pending.length && (
          <section className={styles.panel}>
            <h3>Pending memberships</h3>
            {data.Pending.map((m) => (
              <div key={m.TeamID + '-' + m.UserID} className={styles.bar}>
                <span>
                  {nameOf(data.Users, m.UserID)} ·{' '}
                  {nameOf(data.Teams, m.TeamID)}
                  <small>{m.Source}</small>
                </span>
                <div className={styles.row}>
                  <Button
                    data-cy={'access-approve-' + m.UserID}
                    disabled={!!draft.length}
                    onClick={() =>
                      memberChange('member.add', m.TeamID, m.UserID)
                    }
                  >
                    Review approval
                  </Button>
                  <Button
                    color="dangerlight"
                    data-cy={'access-reject-' + m.UserID}
                    disabled={!!draft.length}
                    onClick={() =>
                      memberChange('member.reject', m.TeamID, m.UserID)
                    }
                  >
                    Reject
                  </Button>
                </div>
              </div>
            ))}
          </section>
        )}
      </div>
      <aside className={styles.aside}>
        <div className={styles.kicker}>Access preview</div>
        {draft.length ? (
          <>
            <h3>{draft.length} assignment changes</h3>
            {draft.map((a) => {
              const domain = data.Domains.find((d) => d.ID === a.EndpointID);
              const old = domain?.Assignments?.[a.TeamID];
              return (
                <div
                  key={a.EndpointID + '-' + a.TeamID}
                  className={styles.divider}
                >
                  <strong>
                    {nameOf(data.Teams, a.TeamID)} ·{' '}
                    {nameOf(data.Environments, a.EndpointID)}
                  </strong>
                  <small>
                    {domain?.Roles?.find((r) => r.ID === old)?.Name || 'None'} →{' '}
                    {domain?.Roles?.find((r) => r.ID === a.RoleID)?.Name ||
                      'None'}
                  </small>
                </div>
              );
            })}
            <p>
              Review affected users and choose a single source for conflicting
              roles before applying.
            </p>
            <div className={styles.row}>
              <Button
                color="default"
                data-cy="access-reset"
                onClick={() => setDraft([])}
              >
                Discard
              </Button>
              <Button
                data-cy="access-review-assign"
                onClick={() =>
                  review(
                    { Action: 'assign', Assignments: draft },
                    'Update group assignments'
                  )
                }
              >
                Review changes
              </Button>
            </div>
          </>
        ) : (
          <>
            <h3>{team?.Name || 'Group access'}</h3>
            {domains.map((d) => (
              <DomainStatus
                key={d.ID}
                data={data}
                domain={d}
                manage={manage}
                teamId={team?.ID}
              />
            ))}
            <div className={styles.note}>
              Legacy grants remain active in comparison mode. Review the
              migration in Roles &amp; permissions before enforcing.
            </div>
          </>
        )}
      </aside>
    </div>
  );

  function memberChange(
    Action: 'member.add' | 'member.remove' | 'member.reject',
    TeamID: number,
    UserID: number
  ) {
    const user = nameOf(data.Users, UserID);
    const group = nameOf(data.Teams, TeamID);
    const title = {
      'member.add': 'Add ' + user + ' to ' + group,
      'member.remove': 'Remove ' + user + ' from ' + group,
      'member.reject': 'Reject ' + user + ' for ' + group,
    };
    review({ Action, TeamID, UserID }, title[Action]);
  }
}

function DomainStatus({
  data,
  domain,
  manage,
  teamId,
}: {
  data: AccessData;
  domain: Domain;
  manage(id: number): void;
  teamId?: number;
}) {
  const role = domain.Roles?.find(
    (r) => r.ID === domain.Assignments?.[teamId || 0]
  );
  const pending = Object.values(data.Decisions?.[domain.ID] || {}).filter((d) =>
    ['pending', 'conflict'].includes(d.Reason)
  );
  return (
    <div className={styles.divider}>
      <div className={styles.bar}>
        <strong>{domainName(data, domain)}</strong>
        <span className={styles.pill}>{role?.Name || 'None'}</span>
      </div>
      <small>
        {domain.Mode} · {domain.Roles?.length || 0} roles
        {!!pending.length && ' · ' + pending.length + ' need review'}
      </small>
      <Button
        color="link"
        data-cy={'access-manage-' + domain.ID}
        onClick={() => manage(domain.ID)}
      >
        Manage roles
      </Button>
    </div>
  );
}
