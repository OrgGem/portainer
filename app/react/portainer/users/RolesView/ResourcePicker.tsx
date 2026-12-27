import { useQuery } from '@tanstack/react-query';

import axios from '@/portainer/services/axios/axios';

import { Button } from '@@/buttons';

import { AccessData, AccessRole, Domain, Target } from './access';
import {
  featureLabel,
  targetKey,
  targetName,
  togglePermission,
} from './permissions';
import styles from './AccessCenter.module.css';

interface Props {
  data: AccessData;
  domain: Domain;
  value: Target;
  kinds?: Target['Kind'][];
  onChange(target: Target): void;
}

export function validTarget(t: Target) {
  return !!t.ID && (t.Kind !== 'service' || !!t.Service?.trim());
}

const resourcesByKind: Record<Target['Kind'], string> = {
  stack: 'Stack',
  service: 'Compose service',
  container: 'Container',
  volume: 'Volume',
  network: 'Network',
  image: 'Image',
};
export function ResourcePicker({
  data,
  domain,
  value,
  onChange,
  kinds,
}: Props) {
  const kind = value.Kind;
  const stack = kind === 'stack' || kind === 'service';
  const resources = useQuery({
    queryKey: ['access-resources', domain.ID, kind],
    queryFn: () => listDockerResources(domain.ID, kind),
    enabled: !stack,
    retry: false,
  });
  const stacks = data.Stacks.filter((s) =>
    domain.Endpoints.includes(s.EndpointID)
  );
  return (
    <div className={styles.stack}>
      <select
        className="form-control"
        aria-label="Resource type"
        value={kind}
        onChange={(e) =>
          onChange({ Kind: e.target.value as Target['Kind'], ID: '' })
        }
      >
        {(kinds || (Object.keys(resourcesByKind) as Target['Kind'][])).map(
          (k) => (
            <option key={k} value={k}>
              {resourcesByKind[k]}
            </option>
          )
        )}
      </select>
      {stack ? (
        <>
          <select
            className="form-control"
            aria-label="Select stack"
            value={value.ID}
            onChange={(e) => {
              const selected = stacks.find(
                (s) => s.ID === Number(e.target.value)
              );
              onChange({
                Kind: kind,
                ID: e.target.value,
                EndpointID: selected?.EndpointID,
              });
            }}
          >
            <option value="">Select a stack</option>
            {stacks.map((s) => (
              <option key={s.ID} value={s.ID}>
                {s.Name} (#{s.ID})
              </option>
            ))}
          </select>
          {kind === 'service' && (
            <input
              aria-label="Compose service name"
              className="form-control"
              placeholder="Compose service name"
              value={value.Service || ''}
              onChange={(e) => onChange({ ...value, Service: e.target.value })}
            />
          )}
        </>
      ) : (
        <>
          <select
            className="form-control"
            aria-label={'Select ' + kind}
            value={value.ID}
            onChange={(e) => onChange({ Kind: kind, ID: e.target.value })}
          >
            <option value="">Select a {kind}</option>
            {resources.data?.map((r) => (
              <option key={r.id} value={r.id}>
                {r.name}
              </option>
            ))}
            {value.ID && !resources.data?.some((r) => r.id === value.ID) && (
              <option value={value.ID}>{value.ID}</option>
            )}
          </select>
          {resources.isFetching && <span>Loading resources…</span>}
          {resources.isError && (
            <p role="alert">
              Resource list unavailable. Use the exact ID or volume name.
            </p>
          )}
          <input
            className="form-control"
            aria-label="Resource ID or volume name"
            value={value.ID}
            placeholder={kind === 'volume' ? 'Volume name' : 'Full Docker ID'}
            onChange={(e) =>
              onChange({ Kind: kind, ID: e.target.value.trim() })
            }
          />
          {kind === 'container' && (
            <small>
              Container IDs change on recreation. Select a Compose service to
              follow replacements.
            </small>
          )}
        </>
      )}
    </div>
  );
}

async function listDockerResources(
  environmentId: number,
  kind: Target['Kind']
) {
  const base = '/endpoints/' + environmentId + '/docker/';
  if (kind === 'volume') {
    const { data } = await axios.get<{ Volumes: { Name: string }[] | null }>(
      base + 'volumes'
    );
    return (data.Volumes || []).map((v) => ({ id: v.Name, name: v.Name }));
  }
  const paths = {
    container: 'containers/json?all=1',
    network: 'networks',
    image: 'images/json',
  };
  if (kind === 'service' || kind === 'stack') return [];
  const { data } = await axios.get<
    { Id: string; Name?: string; Names?: string[]; RepoTags?: string[] }[]
  >(base + paths[kind]);
  return data.map((r) => ({
    id: r.Id,
    name: r.Name || r.Names?.[0]?.replace(/^\//, '') || r.RepoTags?.[0] || r.Id,
  }));
}

interface LimitsProps {
  role: AccessRole;
  data: AccessData;
  replace(targets: Target[]): void;
}

export function ResourceLimits({ role, data, replace }: LimitsProps) {
  const resources = role.Resources || [];
  return (
    <>
      {resources.map((t) => {
        const name = targetName(data, t);
        const limit = t.Permissions;
        function setLimit(Permissions: string[] | null) {
          replace(resources.map((r) => (r === t ? { ...r, Permissions } : r)));
        }
        return (
          <div key={targetKey(t)} className={styles.entry}>
            <div className={styles.bar}>
              <strong>{name}</strong>
              <Button
                color="dangerlight"
                data-cy={'remove-scope-' + t.ID}
                onClick={() => replace(resources.filter((r) => r !== t))}
              >
                Remove
              </Button>
            </div>
            <label className={styles.row}>
              <input
                type="checkbox"
                checked={!!limit}
                onChange={(e) =>
                  setLimit(
                    e.target.checked
                      ? role.Permissions.filter((p) => p !== 'environment.view')
                      : null
                  )
                }
              />
              Limit actions for this resource
            </label>
            {limit && (
              <details open>
                <summary>
                  {limit.length
                    ? limit.length + ' permissions'
                    : 'Deny all actions'}
                </summary>
                {data.Features.filter(
                  (f) =>
                    f.ID !== 'environment.view' &&
                    role.Permissions.includes(f.ID)
                ).map((f) => (
                  <label className={styles.row} key={f.ID}>
                    <input
                      type="checkbox"
                      checked={limit.includes(f.ID)}
                      onChange={(e) =>
                        setLimit(
                          togglePermission(
                            data.Features,
                            limit,
                            f.ID,
                            e.target.checked
                          ).filter((id) => id !== 'environment.view')
                        )
                      }
                    />
                    {featureLabel(f)}
                  </label>
                ))}
              </details>
            )}
          </div>
        );
      })}
    </>
  );
}
