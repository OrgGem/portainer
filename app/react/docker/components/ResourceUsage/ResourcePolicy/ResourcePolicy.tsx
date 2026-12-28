import { useLayoutEffect, useRef, useState } from 'react';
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
import { MemoryProtectionPanel } from './MemoryProtectionPanel';
import { MemoryStatusPanel } from './MemoryStatusPanel';
import { EffectiveResourcePolicy } from './EffectiveResourcePolicy';
import { overrideErrors } from './hostOverrides';
import { matchRules, Quarantine } from './memoryPriority';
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
  const latest = useRef(status);
  useLayoutEffect(() => {
    latest.current = query.isError ? undefined : status;
  }, [query.isError, status]);
  const [reviewRequired, setReviewRequired] = useState(false);
  if (!status)
    return (
      <section className={common.panel}>
        <strong>Resource management</strong> ·{' '}
        {query.isError ? 'Status unavailable' : 'Loading policy…'}
      </section>
    );

  const { revision, sample, supported, ownerId, effective } = status;
  const saved = { ...status.policy, rules: status.policy.rules || [] };
  const policy = draft?.policy ?? saved;
  const dirty = !!draft && !isEqual(policy, saved);
  const stale = !!draft && draft.revision !== revision;
  const transfer = !!ownerId && ownerId !== id;
  const pending = mutation.isLoading;
  const releaseId = mutation.variables?.releaseId;
  const rollingBack =
    !!mutation.variables && !mutation.variables.policy && !releaseId;
  const totalMiB = host?.memory.total
    ? Math.floor(host.memory.total / 1048576)
    : undefined;

  const armed = policy.memoryProtection?.mode === 'enforce';
  const protection = status.memoryProtection;
  const keepOrder = policy.memoryProtection?.keepOrder || [];
  const active = armed
    ? matchRules(keepOrder, protection?.inventory || [])
    : undefined;
  const restricted = active?.blocked[0];
  const targets =
    active?.matches.flatMap((items, index) =>
      keepOrder[index].tier === 'locked' ? [] : items
    ) || [];
  const conflicts = effective
    ? overrideErrors(policy, saved, effective.global)
    : {};
  const missingLimits = !effective && !!(policy.overrides || saved.overrides);
  const error =
    validate(policy, totalMiB) ||
    (missingLimits &&
      !isEqual(policy.overrides, saved.overrides) &&
      'Wait for global settings to refresh before saving host overrides.') ||
    (Object.keys(conflicts).length &&
      (policy.mode === 'inherit'
        ? 'Return to Observe Only to correct host overrides or discard edits.'
        : 'Correct the highlighted host overrides before saving.')) ||
    (restricted &&
      `Lock or exclude ${restricted.name} before enabling stops. Registered collectors require their own container rule.`) ||
    (armed &&
      !targets.length &&
      'Automatic stops require at least one matched target. Wait for fresh inventory or check the keep order.');
  const blocked = query.isError || pending || stale;
  const enforcing = enforces(policy.mode);
  const ready =
    ownerId === id && !!sample?.pressure && sample.pressure !== 'unavailable';
  const canArm =
    policy.mode === 'hybrid' &&
    supported &&
    ready &&
    !!protection?.inventory?.length &&
    !!protection.inventoryToken?.trim() &&
    (protection.sync === 'disabled' ||
      (protection.sync === 'applied' &&
        protection.appliedRevision === revision));
  const canRebind =
    armed &&
    canArm &&
    !blocked &&
    !dirty &&
    !error &&
    protection?.sync === 'applied';
  const takeover = transfer && policy.mode === 'observe';
  const canSave =
    (dirty || takeover) &&
    !blocked &&
    !error &&
    (!armed || canArm) &&
    (!enforcing || (supported && ready));
  const Arrow = open ? ChevronUp : ChevronDown;
  function change(patch: Partial<Policy>) {
    mutation.reset();
    setReviewRequired(false);
    const updated = { ...policy, ...patch };
    if (updated.memoryProtection && updated.mode !== 'hybrid') {
      updated.memoryProtection = {
        ...updated.memoryProtection,
        mode: 'observe',
      };
    }
    if (!updated.memoryProtection) delete updated.memoryProtection;
    if (
      !saved.overrides &&
      updated.overrides &&
      !Object.keys(updated.overrides).length
    )
      delete updated.overrides;
    setDraft({
      revision: draft?.revision ?? revision,
      policy: updated,
    });
  }

  async function release(item: Quarantine) {
    const ok = await confirm({
      title: `Release ${item.name} from quarantine?`,
      message: (
        <p>
          {item.phase !== 'stopped' &&
            'The stop has not been confirmed. Inspect Docker before removing the quarantine. '}
          New deployments can replace this workload once it is released. This
          will not start the container or restore its previous restart policy (
          {item.restartPolicy || 'none'}). Review its limits before restarting
          it.
        </p>
      ),
      confirmButton: buildConfirmButton('Release quarantine'),
    });
    if (ok) mutation.mutate({ revision, releaseId: item.id });
  }

  async function save(rollback: boolean) {
    const binding = !rollback && armed;
    setReviewRequired(false);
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
                {binding && (
                  <>
                    <p>
                      This enables automatic stops on the shared host. During
                      memory pressure Portainer can disable restart and
                      quarantine matching containers, starting at the bottom of
                      the keep order. Services and log forwarding may be
                      interrupted. Review all{' '}
                      {policy.memoryProtection?.keepOrder.length} rules before
                      allowing stops.
                    </p>
                    <p>
                      Saving binds this policy to the current Docker IDs,
                      including replacement containers. Check the following
                      targets.
                    </p>
                    <ul className={styles.recoveryList}>
                      {targets.map((item) => (
                        <li key={item.id}>
                          {item.name} · {item.state} · {item.id}
                        </li>
                      ))}
                    </ul>
                  </>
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
        confirmButton: buildConfirmButton(
          !rollback && armed ? 'Save and allow stops' : action
        ),
      });
      if (!ok) return;
    }
    // Polling can refresh the inventory while the confirmation is open.
    // Return the token for the reviewed snapshot, including names and IDs.
    if (
      binding &&
      (!protection?.inventoryToken?.trim() ||
        latest.current?.revision !== revision ||
        latest.current.memoryProtection?.inventoryToken !==
          protection.inventoryToken ||
        latest.current.ownerId !== ownerId ||
        !isEqual(
          latest.current.memoryProtection?.inventory,
          protection?.inventory
        ) ||
        latest.current.memoryProtection?.sync !== protection?.sync ||
        latest.current.memoryProtection?.appliedRevision !==
          protection?.appliedRevision)
    ) {
      setReviewRequired(true);
      return;
    }
    const memoryInventoryToken = binding
      ? protection?.inventoryToken
      : undefined;
    mutation.mutate(
      rollback ? { revision } : { revision, policy, memoryInventoryToken },
      {
        onSuccess: () => setDraft(undefined),
      }
    );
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
          {!open && !query.isError && !!protection?.quarantines?.length && (
            <span className={common.status}>
              Quarantined · {protection.quarantines.length}
            </span>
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
          {!query.isError && protection && (
            <MemoryStatusPanel
              status={protection}
              armed={saved.memoryProtection?.mode === 'enforce'}
              id={id}
              revision={revision}
              blocked={blocked || dirty}
              release={release}
            />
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
              {effective && !query.isError && (
                <EffectiveResourcePolicy
                  effective={effective}
                  policy={policy}
                  previewDraft={dirty && !error}
                  errors={conflicts}
                  change={change}
                />
              )}
              {policy.mode !== 'inherit' && (
                <>
                  {missingLimits && (
                    <p role="status">
                      Host overrides are hidden until global settings refresh.
                    </p>
                  )}
                  {!effective && !missingLimits && !error && (
                    <Capacity policy={policy} host={host} />
                  )}
                  <MemoryProtectionPanel
                    protection={policy.memoryProtection}
                    status={protection}
                    availableMiB={
                      sample?.pressure && sample.pressure !== 'unavailable'
                        ? sample.availableMiB
                        : undefined
                    }
                    totalMiB={totalMiB}
                    canArm={canArm}
                    change={(memoryProtection) => change({ memoryProtection })}
                  />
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
            {reviewRequired && (
              <p role="alert">
                Host inventory or policy status changed. Review the current
                targets and confirm again.
              </p>
            )}
            {armed && !canArm && (
              <p role="alert">
                Wait for verified host and memory protection status, or disable
                automatic stops before saving.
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
                    (releaseId
                      ? 'Unable to release this workload. Check quarantine status and retry.'
                      : 'Unable to update the policy. Check the current revision and try again.')}
              </p>
            )}
            {mutation.isSuccess &&
              mutation.data?.revision === revision &&
              !query.isError &&
              !(rollingBack && status.rollbackPending) &&
              (releaseId ? (
                <p role="status">
                  Workload released. Portainer did not start the container.
                </p>
              ) : rollingBack &&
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
                {canRebind && (
                  <button
                    type="button"
                    className="btn btn-default"
                    onClick={() => save(false)}
                  >
                    Review and rebind targets
                  </button>
                )}
                {draft && (
                  <button
                    type="button"
                    className="btn btn-default"
                    disabled={pending}
                    onClick={() => {
                      setDraft(undefined);
                      setReviewRequired(false);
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
