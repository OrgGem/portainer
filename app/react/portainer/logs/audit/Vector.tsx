import { useMutation } from '@tanstack/react-query';
import { useState } from 'react';
import { Plus, RadioTower } from 'lucide-react';

import { Button } from '@@/buttons';

import { Categories } from './Policy';
import { Replay } from './Replay';
import { auditError, submit } from './api';
import { Notice, timestamp } from './common';
import { Destination, Settings, Status, VectorStatus } from './types';
import styles from './Audit.module.css';

const validSlug = /^[a-z0-9-]{1,40}$/;

export function invalidDestination(d: Destination) {
  return (
    !validSlug.test(d.id) ||
    !validSlug.test(d.profile) ||
    !d.name.trim() ||
    !/^https:\/\/[^\s/?#@]+\/audit$/.test(d.url) ||
    (!d.categories?.length && !d.authentication) ||
    !Number.isSafeInteger(d.environmentId) ||
    d.environmentId < (d.mode === 'dedicated' ? 0 : 1) ||
    (d.authentication && d.environmentId !== 0)
  );
}

const blank: Destination = {
  id: '',
  name: '',
  mode: 'dedicated',
  enabled: false,
  url: '',
  profile: '',
  hideIP: true,
  authentication: false,
  categories: [],
  environmentId: 0,
};

export function Vector({
  draft,
  status,
  onChange,
  dirty,
}: {
  draft: Settings;
  status?: Status;
  onChange(change: Partial<Settings>): void;
  dirty: boolean;
}) {
  const [selected, setSelected] = useState(0);
  const destination = draft.destinations[selected];
  return (
    <>
      <h3>Vector forwarding</h3>
      <p>
        Use a trusted receiver on an internal network. Each destination has an
        independent checkpoint. Configure Elasticsearch, Loki or S3 at the
        receiver.
      </p>
      <div className={styles.row}>
        {draft.destinations.map((d, index) => (
          <Button
            key={index}
            color={selected === index ? 'primary' : 'default'}
            aria-pressed={selected === index}
            onClick={() => setSelected(index)}
            data-cy={`audit-vector-${index}`}
          >
            {d.name || `Destination ${index + 1}`}
          </Button>
        ))}
        {draft.destinations.length < 2 && (
          <Button
            color="default"
            icon={Plus}
            data-cy="audit-add-destination"
            onClick={() => {
              setSelected(draft.destinations.length);
              onChange({ destinations: [...draft.destinations, blank] });
            }}
          >
            Add destination
          </Button>
        )}
      </div>
      {destination && (
        <Receiver
          key={selected}
          value={destination}
          status={status?.destinations?.find((s) => s.id === destination.id)}
          dirty={dirty}
          update={(patch) =>
            onChange({
              destinations: draft.destinations.map((d, index) =>
                index === selected ? { ...d, ...patch } : d
              ),
            })
          }
          remove={() => {
            setSelected(0);
            onChange({
              destinations: draft.destinations.filter(
                (_, index) => index !== selected
              ),
            });
          }}
        />
      )}
    </>
  );
}

function Receiver({
  value,
  status,
  dirty,
  update,
  remove,
}: {
  value: Destination;
  status?: VectorStatus;
  dirty: boolean;
  update(patch: Partial<Destination>): void;
  remove(): void;
}) {
  const test = useMutation({
    mutationFn: (receiver: Destination) =>
      submit<{ state: string }>('vector/test', receiver),
  });
  const valid = !invalidDestination(value);
  const scoped = value.mode !== 'dedicated';
  const authenticationAllowed = !scoped && value.environmentId === 0;
  function change(patch: Partial<Destination>) {
    test.reset();
    update(patch);
  }
  return (
    <>
      {status && <ReceiverStatus status={status} />}
      <div className={styles.inputs}>
        <label>
          Destination ID
          <input
            className="form-control"
            value={value.id}
            maxLength={40}
            onChange={(e) => change({ id: e.target.value })}
            placeholder="audit-primary"
          />
        </label>
        <label>
          Display name
          <input
            className="form-control"
            value={value.name}
            maxLength={80}
            onChange={(e) => change({ name: e.target.value })}
          />
        </label>
        <label>
          Receiver type
          <select
            className="form-control"
            value={value.mode}
            onChange={(e) =>
              change({
                mode: e.target.value as Destination['mode'],
                authentication: false,
              })
            }
          >
            <option value="dedicated">Dedicated Vector</option>
            <option value="managed">Managed Vector</option>
            <option value="external">External Vector</option>
          </select>
        </label>
        <label>
          Environment ID
          <input
            className="form-control"
            type="number"
            min={scoped ? 1 : 0}
            value={scoped && !value.environmentId ? '' : value.environmentId}
            onChange={(e) =>
              change({
                environmentId: Number(e.target.value),
                authentication: false,
              })
            }
          />
        </label>
        <label className={styles.wide}>
          Receiver URL
          <input
            className="form-control"
            type="url"
            maxLength={512}
            placeholder="https://vector.internal:8443/audit"
            value={value.url}
            onChange={(e) => change({ url: e.target.value })}
          />
        </label>
        <label>
          mTLS profile
          <input
            className="form-control"
            maxLength={40}
            value={value.profile}
            placeholder="production"
            onChange={(e) => change({ profile: e.target.value })}
          />
        </label>
      </div>
      <small>
        Use lowercase letters, numbers and dashes for IDs and profiles. The
        HTTPS endpoint must end in /audit and contain no credentials.
      </small>
      {scoped ? (
        <Notice>
          Enter the environment ID of a synced collector with an isolated audit
          receiver. Sharing is restricted to activity in that environment.
        </Notice>
      ) : (
        <p>
          Use environment ID 0 to allow server-wide events. A positive ID limits
          forwarding to that environment.
        </p>
      )}
      <details>
        <summary>Configure the profile on the Server</summary>
        <p>
          Provision{' '}
          <code>
            /run/secrets/portainer-audit-vector/
            {validSlug.test(value.profile) ? value.profile : 'PROFILE'}/
          </code>{' '}
          with files named url, scope, ca.pem, client.pem and client.key. Keep
          the private key at mode 0600.
        </p>
        <p>
          The URL must match the receiver exactly. The scope file must contain{' '}
          <code>
            {value.mode}:{value.environmentId}
          </code>
          .
        </p>
      </details>
      <h3>Forwarded activity</h3>
      <Categories
        selected={value.categories || []}
        onChange={(categories) => change({ categories })}
      />
      <label className={styles.check}>
        <input
          type="checkbox"
          disabled={!authenticationAllowed}
          checked={value.authentication}
          onChange={(e) => change({ authentication: e.target.checked })}
        />
        Include authentication records
      </label>
      <label className={styles.check}>
        <input
          type="checkbox"
          checked={value.hideIP}
          onChange={(e) => change({ hideIP: e.target.checked })}
        />
        Hide origin IP addresses
      </label>
      <details>
        <summary>Example JSON · synthetic event</summary>
        <pre className={styles.json}>
          {JSON.stringify(
            {
              schemaVersion: 1,
              id: 'sample',
              category: value.categories?.[0] || 'authentication',
              actor: { type: 'user', id: 1, name: 'sample-user' },
              environmentId: value.environmentId || undefined,
              result: 'succeeded',
              origin: value.hideIP ? undefined : '192.0.2.1',
            },
            null,
            2
          )}
        </pre>
      </details>
      <div className={styles.row}>
        <Button
          data-cy="audit-test-vector"
          icon={RadioTower}
          color="default"
          disabled={!valid || test.isLoading}
          onClick={() => test.mutate(value)}
        >
          {test.isLoading ? 'Testing…' : 'Test connection'}
        </Button>
        <small>Sends a synthetic event only.</small>
      </div>
      {test.isError && <Notice warning>{auditError(test.error)}</Notice>}
      {test.data && (
        <Notice>
          {test.data.state}. Check the sink separately for delivery.
        </Notice>
      )}
      <label className={styles.check}>
        <input
          type="checkbox"
          checked={value.enabled}
          onChange={(e) => change({ enabled: e.target.checked })}
        />
        Enable forwarding
      </label>
      <p>
        New destinations and changed scopes start from now. Pausing and resuming
        an unchanged destination continues from its checkpoint. Retention can
        remove unsent events.
      </p>
      {value.enabled && !dirty && (
        <Replay id={value.id} current={status?.job} />
      )}
      <Button
        color="dangerlight"
        data-cy="audit-remove-destination"
        onClick={remove}
      >
        Remove destination from draft
      </Button>
    </>
  );
}

export function ReceiverStatus({ status }: { status: VectorStatus }) {
  return (
    <Notice warning={!!(status.gap || status.lastError || status.rejected)}>
      <strong>{status.state}</strong> · {status.sent} sent · Last
      acknowledgement {status.lastAck ? timestamp(status.lastAck) : 'pending'}
      <div>
        {status.pending !== undefined
          ? `${status.pending} pending`
          : `${status.activityLag ?? 0} activity records to scan`}
        {status.authenticationPending && ' · Authentication pending'}
        {status.oldestPending
          ? ` · Oldest pending ${timestamp(status.oldestPending)}`
          : ''}
      </div>
      {!!status.rejected && <div>{status.rejected} rejected</div>}
      {status.gap && <div>Gap detected. Some records could not be sent.</div>}
      {status.lastError && <div>{status.lastError}</div>}
      {!!status.retryAt && <div>Next retry {timestamp(status.retryAt)}</div>}
    </Notice>
  );
}
