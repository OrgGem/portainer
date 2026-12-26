import { useState } from 'react';
import { useCurrentStateAndParams } from '@uirouter/react';
import { ChevronDown, ChevronUp, ShieldCheck } from 'lucide-react';
import { isEqual } from 'lodash';

import { useSettings } from '@/react/portainer/settings/queries';
import { defaultPolicy } from '@/react/portainer/settings/SettingsView/runtimeResourcePolicy';

import { confirm } from '@@/modals/confirm';
import { buildConfirmButton } from '@@/modals/utils';

import { Workload } from '../workloads';
import { ResourceUsage } from '../types';
import { formatMetric } from '../MiniMetric';
import common from '../Monitoring.module.css';

import { useResourcePolicy } from './useResourcePolicy';
import { PolicyFields } from './PolicyFields';
import { WorkloadRules } from './WorkloadRules';
import { PolicyStatus } from './PolicyStatus';
import { Policy } from './types';
import { enforces, modes, parseTarget, validate } from './policy';
import styles from './ResourcePolicy.module.css';

interface Props {
  id: number;
  source: ReturnType<typeof useResourcePolicy>;
  workloads: Workload[];
  host?: ResourceUsage;
}

export function ResourcePolicy({ id, source, workloads, host }: Props) {
  const { params } = useCurrentStateAndParams();
  const focus = parseTarget(params.resource);
  const [open, setOpen] = useState(!!focus);
  const [draft, setDraft] = useState<{ policy: Policy; revision: number }>();
  const { query, mutation } = source;
  const status = query.data;
  if (!status)
    return (
      <section className={common.panel}>
        <strong>Resource management</strong> ·{' '}
        {query.isError ? 'Status unavailable' : 'Loading policy…'}
      </section>
    );

  const { revision, sample, supported, ownerId } = status;
  const saved = { ...status.policy, rules: status.policy.rules || [] };
  const policy = draft?.policy ?? saved;
  const dirty = !!draft && !isEqual(policy, saved);
  const stale = !!draft && draft.revision !== revision;
  const transfer = !!ownerId && ownerId !== id;
  const pending = mutation.isLoading;
  const rollingBack = !!mutation.variables && !mutation.variables.policy;
  const error = validate(policy);
  const blocked = query.isError || pending || stale;
  const enforcing = enforces(policy.mode);
  const ready =
    ownerId === id && !!sample?.pressure && sample.pressure !== 'unavailable';
  const takeover = transfer && policy.mode === 'observe';
  const canSave =
    (dirty || takeover) &&
    !blocked &&
    !error &&
    (!enforcing || (supported && ready));
  const Arrow = open ? ChevronUp : ChevronDown;
  function change(patch: Partial<Policy>) {
    mutation.reset();
    setDraft({
      revision: draft?.revision ?? revision,
      policy: { ...policy, ...patch },
    });
  }

  async function save(rollback: boolean) {
    if (rollback || enforcing || transfer) {
      const action = rollback
        ? 'Roll back adjustments'
        : `Save ${modes[policy.mode]}`;
      const ok = await confirm({
        title: `${action} for this Docker host?`,
        message: (
          <>
            {rollback ? (
              <p>
                Portainer will switch to Observe Only and try to restore
                eligible settings. It keeps protective ceilings and does not
                lower hard memory limits. If the host cannot safely restore all
                limits, check History and retry the remaining adjustments after
                the host recovers.
              </p>
            ) : (
              <>
                {enforcing && (
                  <p>
                    Portainer waits for a fresh sample before accepting new
                    containers. New and recreated containers can be blocked if
                    the host budget is exhausted. All environments connected to
                    this Docker daemon share the policy.
                  </p>
                )}
                {policy.mode === 'hybrid' && (
                  <p>
                    Portainer can change limits on live workloads, including
                    existing containers matched by{' '}
                    {policy.rules.filter((r) => r.adopt).length} opt-in rules.
                    This can affect performance.
                  </p>
                )}
              </>
            )}
            {transfer && (
              <p>
                This environment will take over sampling from environment{' '}
                {ownerId}.
              </p>
            )}
          </>
        ),
        confirmButton: buildConfirmButton(action),
      });
      if (!ok) return;
    }
    mutation.mutate(rollback ? { revision } : { revision, policy }, {
      onSuccess: () => setDraft(undefined),
    });
  }

  return (
    <section className={common.panel} data-cy="resource-management">
      <button
        type="button"
        className={styles.heading}
        onClick={() => setOpen(!open)}
        aria-expanded={open}
      >
        <span className={common.tools}>
          <ShieldCheck size={18} />
          <strong className={common.title}>Resource management</strong>
          <span className={styles.badge}>{modes[saved.mode]}</span>
          {query.isError
            ? 'Status unavailable'
            : sample?.pressure && (
                <span
                  className={common.status}
                  data-ok={sample.pressure === 'normal'}
                >
                  Pressure · {sample.pressure}
                </span>
              )}
          {!open && !query.isError && !!status.recoveries?.length && (
            <span className={common.status}>
              Pending recoveries · {status.recoveries.length}
            </span>
          )}
          {!open && !query.isError && status.rollbackPending && (
            <span className={common.status}>Rollback pending</span>
          )}
          {!open && dirty && <small>Unsaved changes</small>}
        </span>
        <span className={common.tools}>
          {open ? 'Collapse' : 'Manage'} <Arrow size={16} />
        </span>
      </button>
      {open && (
        <div className={styles.body}>
          {query.isError ? (
            <p role="alert">
              Unable to refresh this policy. Editing is paused until a new
              sample arrives.
            </p>
          ) : (
            <PolicyStatus status={status} id={id} />
          )}
          {transfer && (
            <p role="alert">
              This Docker host is shared. Saving here transfers sampling from
              environment {ownerId}.
            </p>
          )}
          {focus && (
            <p>
              Selected workload · <strong>{focus.target}</strong>
              {policy.mode === 'inherit' &&
                ' · Choose Observe Only to preview a rule.'}
            </p>
          )}
          <form
            noValidate
            onSubmit={(e) => {
              e.preventDefault();
              if (canSave) save(false);
            }}
          >
            <fieldset disabled={blocked} className={styles.form}>
              <PolicyFields
                policy={policy}
                supported={supported}
                change={change}
              />
              {policy.mode !== 'inherit' && (
                <>
                  {!error && <Capacity policy={policy} host={host} />}
                  <WorkloadRules
                    rules={policy.rules}
                    workloads={workloads}
                    focus={focus}
                    change={(rules) => change({ rules })}
                  />
                </>
              )}
            </fieldset>
            {enforcing && supported && !ready && (
              <p role="alert">
                Save Observe Only here and wait for the first valid host sample
                before enforcing limits.
              </p>
            )}
            {policy.mode === 'inherit' && draft && (
              <p>
                Inherit keeps your rules and reserve settings inactive. Select
                another mode to review or edit them.
              </p>
            )}
            {error && <p role="alert">{error}</p>}
            {stale && (
              <p role="alert">
                Another administrator changed this policy. Discard edits to load
                revision {revision}.
              </p>
            )}
            {mutation.isError && (
              <p role="alert">
                {rollingBack
                  ? 'Rollback was not confirmed. The host may already be in Observe Only. Review the latest mode and History before retrying.'
                  : mutation.error.response?.data?.message ||
                    'Unable to update the policy. Check the current revision and try again.'}
              </p>
            )}
            {mutation.isSuccess &&
              mutation.data?.revision === revision &&
              !query.isError &&
              !(rollingBack && status.rollbackPending) &&
              (rollingBack &&
              status.rollbackPending === undefined &&
              status.canRollback ? (
                <p role="alert">
                  Rollback incomplete. Check History and retry when the
                  remaining adjustments can be restored safely.
                </p>
              ) : (
                <p role="status">
                  {rollingBack && status.rollbackPending === false
                    ? 'Rollback complete'
                    : 'Policy updated'}{' '}
                  · {modes[saved.mode]}
                </p>
              ))}
            {saved.mode === 'hybrid' && policy.mode !== 'hybrid' && (
              <p>
                Changing mode stops live tuning. Previous adjustments remain
                until you roll them back.
              </p>
            )}
            <div className={styles.row}>
              <div className={common.tools}>
                <button
                  type="submit"
                  className="btn btn-primary"
                  data-cy="save-resource-policy"
                  disabled={!canSave}
                >
                  {pending ? 'Updating…' : 'Save policy'}
                </button>
                {draft && (
                  <button
                    type="button"
                    className="btn btn-default"
                    disabled={pending}
                    onClick={() => {
                      setDraft(undefined);
                      mutation.reset();
                    }}
                  >
                    Discard edits
                  </button>
                )}
                <small>Revision {revision}</small>
              </div>
              {status.canRollback && (
                <button
                  type="button"
                  className="btn btn-default"
                  disabled={dirty || blocked}
                  onClick={() => save(true)}
                >
                  Roll back adjustments
                </button>
              )}
            </div>
          </form>
        </div>
      )}
    </section>
  );
}

function Capacity({ policy, host }: { policy: Policy; host?: ResourceUsage }) {
  const settings = useSettings((value) => ({
    ...defaultPolicy,
    ...value.RuntimeResourcePolicy,
  }));
  if (settings.isError || !settings.data) {
    return (
      <p role="status">
        {settings.isError
          ? 'Global limits unavailable. Check Settings before enforcing limits.'
          : 'Loading global limits…'}
      </p>
    );
  }
  const limits = settings.data;
  const cpu = Math.min(limits.HostCPUPercent, 100 - policy.reserveCPU);
  const ram = Math.min(limits.HostMemoryPercent, 100 - policy.reserveMemory);
  const total = host?.memory.total;
  const memory =
    total &&
    Math.max(
      0,
      Math.min((total * ram) / 100, total - policy.minAvailableMiB * 1048576)
    );
  return (
    <div className={styles.budget}>
      <strong>
        {policy.mode === 'observe'
          ? 'Preview for Static and Hybrid'
          : 'Host budget'}
      </strong>
      <span>
        CPU ≤ {cpu}%{' '}
        {host?.cpu.total &&
          `· ${formatMetric((host.cpu.total * cpu) / 100, 'cores')}`}
      </span>
      <span>
        Memory ≤ {ram}% {memory != null && `· ${formatMetric(memory, 'bytes')}`}
      </span>
      <span>
        New container ceilings · CPU {Math.min(limits.CPUPercent, cpu)}% ·
        Memory {Math.min(limits.MemoryPercent, ram)}%
      </span>
      <small>
        Settings · Host CPU {limits.HostCPUPercent}% · Host memory{' '}
        {limits.HostMemoryPercent}% · Global enforcement{' '}
        {limits.Enabled ? 'on' : 'off'}. Host reserves, workload rules and
        available memory can further restrict new allocations.
      </small>
      {memory === 0 && (
        <span role="alert">
          The memory reserve leaves no capacity for containers.
        </span>
      )}
    </div>
  );
}
