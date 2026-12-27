import { useState } from 'react';
import { useCurrentStateAndParams } from '@uirouter/react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Eye, History, RefreshCw, ShieldCheck, Users } from 'lucide-react';

import { Button } from '@@/buttons';

import { AccessData, groupDomains, loadAccess, Review, Target } from './access';
import { AccessReview } from './AccessReview';
import { GroupAccess } from './GroupAccess';
import { RolePermissions } from './RolePermissions';
import { EffectiveAccess } from './EffectiveAccess';
import { AccessHistory } from './AccessHistory';
import styles from './AccessCenter.module.css';

const tabs = [
  { id: 'groups', label: 'Group access', icon: Users },
  { id: 'roles', label: 'Roles & permissions', icon: ShieldCheck },
  { id: 'effective', label: 'Effective access', icon: Eye },
  { id: 'history', label: 'History', icon: History },
];

export function AccessCenter() {
  const query = useQuery({
    queryKey: ['access-center'],
    queryFn: loadAccess,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: false,
  });
  const [success, setSuccess] = useState('');
  if (query.isLoading) return <p>Loading access control…</p>;
  if (query.isError)
    return (
      <p role="alert">
        Unable to load access control.{' '}
        <Button data-cy="access-retry" onClick={() => query.refetch()}>
          Retry
        </Button>
      </p>
    );
  return (
    <div className={styles.center}>
      {success && (
        <div className={styles.note} role="status">
          {success}
        </div>
      )}
      <Workspace data={query.data} onSuccess={setSuccess} />
    </div>
  );
}

function Workspace({
  data,
  onSuccess,
}: {
  data: AccessData;
  onSuccess: (text: string) => void;
}) {
  const { params } = useCurrentStateAndParams();
  const client = useQueryClient();
  const [tab, setTab] = useState(
    tabs.find((t) => t.id === params.tab)?.id || 'groups'
  );
  const [environmentId, setEnvironmentId] = useState(
    Number(params.environmentId) || 0
  );
  const [groupId, setGroupId] = useState(Number(params.groupId) || 0);
  const [teamId, setTeamId] = useState(Number(params.teamId) || 0);
  const [current, setCurrent] = useState<Review>();
  const [refresh, setRefresh] = useState(0);
  const [focusId, setFocusId] = useState(environmentId);
  const domains = groupDomains(data, groupId, environmentId);
  function review(change: Review['change'], label: string) {
    setCurrent({ change, label });
    onSuccess('');
  }
  const initialTarget: Target | undefined =
    ['stack', 'container', 'service', 'volume', 'network', 'image'].includes(
      params.resourceKind
    ) &&
    params.resourceId &&
    environmentId === Number(params.environmentId)
      ? {
          Kind: params.resourceKind,
          ID: String(params.resourceId),
          EndpointID: environmentId,
        }
      : undefined;

  return (
    <>
      <div className={styles.bar}>
        <div>
          Assign one effective role per user and environment through groups
          (Portainer teams).
          <small>
            Portainer administrators have full access. Docker Standalone
            connections to the same daemon share roles.
          </small>
        </div>
        <Button
          color="default"
          icon={RefreshCw}
          data-cy="access-refresh"
          onClick={() => {
            setRefresh(refresh + 1);
            onSuccess('');
            client.invalidateQueries(['access-center']);
          }}
        >
          Reload saved
        </Button>
      </div>
      <nav className={styles.tabs} aria-label="Access control">
        {tabs.map(({ id, label, icon: Icon }) => (
          <button
            key={id}
            data-cy={'access-tab-' + id}
            type="button"
            aria-pressed={tab === id}
            onClick={() => setTab(id)}
          >
            <Icon size={16} />
            {label}
            {id === 'groups' && !!data.Pending.length && (
              <span className={styles.pill}>{data.Pending.length} pending</span>
            )}
          </button>
        ))}
      </nav>
      <div className={styles.bar}>
        <div className={styles.row}>
          <label htmlFor="access-filter">Environment</label>
          <select
            className="form-control"
            id="access-filter"
            value={environmentId}
            onChange={(e) => {
              setEnvironmentId(Number(e.target.value));
              setFocusId(Number(e.target.value));
            }}
          >
            <option value={0}>
              {groupId ? 'All in environment group' : 'All environments'}
            </option>
            {data.Environments.filter(
              (e) => !groupId || e.GroupID === groupId
            ).map((e) => (
              <option key={e.ID} value={e.ID}>
                {e.Name}
              </option>
            ))}
          </select>
          {!!groupId && (
            <Button
              color="link"
              data-cy="access-clear-group"
              onClick={() => setGroupId(0)}
            >
              Clear environment group filter
            </Button>
          )}
        </div>
        <span className={styles.muted}>
          Revision {data.Revision} · {domains.length} Docker hosts
        </span>
      </div>
      {domains.length === 0 && (
        <p className={styles.warning}>
          No supported Docker environments match this view.
        </p>
      )}
      <div key={data.Revision + '-' + refresh}>
        {tab === 'groups' && (
          <GroupAccess
            data={data}
            domains={domains}
            review={review}
            teamId={teamId}
            selectTeam={setTeamId}
            manage={(id) => {
              setFocusId(id);
              setTab('roles');
            }}
          />
        )}
        {tab === 'roles' && (
          <RolePermissions
            data={data}
            domains={domains}
            review={review}
            focusId={focusId}
            select={setFocusId}
            initialTarget={initialTarget}
          />
        )}
        {tab === 'effective' && (
          <EffectiveAccess
            data={data}
            domains={domains}
            review={review}
            initialUser={Number(params.userId)}
            initialTarget={initialTarget}
          />
        )}
        {tab === 'history' && (
          <AccessHistory
            data={data}
            domains={domains}
            review={review}
            filtered={!!(environmentId || groupId)}
          />
        )}
      </div>
      {current && (
        <AccessReview
          data={data}
          current={current}
          close={() => setCurrent(undefined)}
          applied={async () => {
            setCurrent(undefined);
            onSuccess(
              'Access updated. New requests use the saved permissions. Refresh other open sessions to update their controls.'
            );
            await client.invalidateQueries();
          }}
        />
      )}
    </>
  );
}
