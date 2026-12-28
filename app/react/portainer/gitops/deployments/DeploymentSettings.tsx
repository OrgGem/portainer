import clsx from 'clsx';
import { useState } from 'react';

import { useId } from '@/react/hooks/useId';

import { Alert } from '@@/Alert';
import { Button } from '@@/buttons';

interface Policy {
  DualApproval: boolean;
  Repository: string;
  Workflow: string;
  PublicKey: string;
  PromoteFrom: number;
}

type Mode = 'manual' | 'automatic' | 'approval';

export const modeLabels: Record<Mode, string> = {
  manual: 'Manual',
  automatic: 'Automatic',
  approval: 'Require approval',
};

const modes: { id: Mode; description: string }[] = [
  {
    id: 'manual',
    description:
      'Use Pull and redeploy on the Stack tab. Ignore polling and webhooks for this stack.',
  },
  {
    id: 'automatic',
    description:
      'Pull and deploy new Git revisions without review using a deployment identity.',
  },
  {
    id: 'approval',
    description:
      'Detect Git changes and wait for an administrator to approve each deployment.',
  },
];

export interface DeploymentSettingsData {
  Mode: Mode;
  Revision: number;
  LegacyMode?: boolean;
  ApprovalRequired: boolean;
  Policy?: Policy;
  WatchPaths: string[] | null;
  IdentityID?: number;
  IdentityName?: string;
  IdentityValid?: boolean;
  IdentityOptions?: { ID: number; Username: string }[];
  PollingInterval?: string;
  WebhookEnabled?: boolean;
  AutomationRestricted?: boolean;
  Agent?: boolean;
}

export interface DeploymentSettingsRequest {
  Action: 'settings';
  Mode: Mode;
  Revision: number;
  IdentityID: number;
  Enabled: boolean;
  Policy: Policy;
  Paths: string[];
}

export function DeploymentSettings({
  data,
  busy,
  save,
}: {
  data: DeploymentSettingsData;
  busy: boolean;
  save: (input: DeploymentSettingsRequest) => void;
}) {
  const group = useId();
  const [mode, setMode] = useState(data.Mode);
  const [identity, setIdentity] = useState(data.IdentityID || 0);
  const enabled = mode === 'approval';
  const automatic = mode === 'automatic';
  const eligible = data.IdentityOptions?.some((user) => user.ID === identity);
  const [dual, setDual] = useState(!!data.Policy?.DualApproval);
  const [signed, setSigned] = useState(!!data.Policy?.PublicKey);
  const [repo, setRepo] = useState(data.Policy?.Repository || '');
  const [workflow, setWorkflow] = useState(
    data.Policy?.Workflow || '.github/workflows/staging.yml@refs/heads/main'
  );
  const [publicKey, setPublicKey] = useState(data.Policy?.PublicKey || '');
  const [staging, setStaging] = useState(
    data.Policy?.PromoteFrom ? String(data.Policy.PromoteFrom) : ''
  );
  const invalidTrust =
    enabled &&
    signed &&
    (!repo.trim() ||
      !workflow.trim() ||
      !publicKey.trim() ||
      (!!staging &&
        (!Number.isSafeInteger(Number(staging)) || Number(staging) < 1)));

  const [paths, setPaths] = useState(data.WatchPaths?.join(', ') || '');

  return (
    <fieldset
      disabled={busy}
      className="min-w-0 space-y-3 rounded-lg border border-solid border-gray-3 p-4 th-dark:border-gray-8"
    >
      <legend className="sr-only">Deployment mode</legend>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h4 className="m-0 text-sm font-semibold">Deployment mode</h4>
        <div className="flex flex-wrap gap-4 text-xs">
          <span>Source polling · {data.PollingInterval || 'Off'}</span>
          <span>Stack webhook · {data.WebhookEnabled ? 'On' : 'Off'}</span>
        </div>
      </div>
      <div className="grid gap-3 md:grid-cols-3">
        {modes.map(({ id, description }) => (
          <label
            key={id}
            className={clsx(
              'm-0 flex cursor-pointer items-start gap-2 rounded-lg border border-solid p-3 hover:border-blue-7',
              mode === id
                ? 'border-blue-7 bg-blue-2 th-highcontrast:bg-blue-10 th-dark:bg-blue-11'
                : 'border-gray-3 th-dark:border-gray-8'
            )}
          >
            <input
              type="radio"
              name={group}
              value={id}
              aria-label={modeLabels[id]}
              aria-describedby={`${group}-${id}`}
              checked={mode === id}
              onChange={() => setMode(id)}
            />
            <span>
              <span className="block font-semibold">{modeLabels[id]}</span>
              <span
                className="mt-1 block text-sm font-normal"
                id={`${group}-${id}`}
              >
                {description}
              </span>
            </span>
          </label>
        ))}
      </div>

      {mode === 'manual' && data.LegacyMode && data.Mode === 'manual' && (
        <p className="text-sm">
          This stack still follows the source schedule. Save Manual to keep
          automatic updates off if you enable polling or a webhook later.
        </p>
      )}
      {automatic && (
        <DeploymentIdentity
          data={data}
          identity={eligible ? identity : 0}
          onChange={setIdentity}
        />
      )}
      {(enabled || automatic) &&
        !data.PollingInterval &&
        !data.WebhookEnabled && (
          <Alert color={automatic ? 'warn' : 'info'}>
            <span>
              No trigger configured. To detect changes, enable polling in{' '}
              <strong>App Delivery → Sources → Settings → Edit</strong> for the
              shared source, or choose{' '}
              <strong>Stack → Edit stack settings → Create a Webhook</strong>{' '}
              and connect it to your CI.
            </span>
          </Alert>
        )}
      {data.ApprovalRequired && !enabled && (
        <Alert color="warn">
          Saving removes the approval requirement, clears any signed CI,
          promotion and dual approval rules, and expires pending reviews.
        </Alert>
      )}
      {enabled && (
        <fieldset className="space-y-3">
          <legend className="text-sm font-semibold">
            Release requirements
          </legend>
          {data.Agent && (
            <p>
              Approval requires an online Docker Standalone Agent. If the Docker
              host changes, check changes again before deploying.
            </p>
          )}
          <label className="block">
            Watched paths
            <input
              className="form-control mt-1"
              placeholder="apps/api, shared"
              value={paths}
              onChange={(e) => setPaths(e.target.value)}
            />
          </label>
          <p>
            Separate repository paths with commas. Leave blank for the whole
            repository. Compose files are always checked.
          </p>
          <label className="flex items-center gap-2">
            <input
              type="checkbox"
              checked={dual}
              onChange={(e) => setDual(e.target.checked)}
            />
            Require two different administrators
          </label>
          <label className="flex items-center gap-2">
            <input
              type="checkbox"
              checked={signed}
              onChange={(e) => setSigned(e.target.checked)}
            />
            Require a signed CI result
          </label>
          {signed && (
            <div className="grid gap-3 md:grid-cols-2">
              <label>
                Application repository
                <input
                  className="form-control mt-1"
                  value={repo}
                  placeholder="owner/repository"
                  onChange={(e) => setRepo(e.target.value)}
                />
              </label>
              <label>
                Trusted workflow and branch
                <input
                  className="form-control mt-1"
                  value={workflow}
                  onChange={(e) => setWorkflow(e.target.value)}
                />
              </label>
              <label>
                Ed25519 public key (base64)
                <input
                  className="form-control mt-1"
                  value={publicKey}
                  onChange={(e) => setPublicKey(e.target.value)}
                />
              </label>
              <label>
                Promote from staging stack ID (optional)
                <input
                  type="number"
                  min={1}
                  className="form-control mt-1"
                  value={staging}
                  placeholder="Leave blank for staging"
                  onChange={(e) => setStaging(e.target.value)}
                />
              </label>
              <p className="md:col-span-2">
                Only enter the public key. Promotion requires the same signed
                build and images as the latest successful staging deployment.
              </p>
            </div>
          )}
        </fieldset>
      )}
      <Button
        data-cy="git-save"
        color="light"
        disabled={busy || invalidTrust || (automatic && !eligible)}
        onClick={() =>
          save({
            Action: 'settings',
            Mode: mode,
            Revision: data.Revision ?? 0,
            IdentityID: automatic ? identity : 0,
            Enabled: enabled,
            Policy: {
              DualApproval: enabled && dual,
              Repository: enabled && signed ? repo.trim() : '',
              Workflow: enabled && signed ? workflow.trim() : '',
              PublicKey: enabled && signed ? publicKey.trim() : '',
              PromoteFrom: enabled && signed && staging ? Number(staging) : 0,
            },
            Paths: enabled
              ? paths
                  .split(',')
                  .map((p) => p.trim())
                  .filter(Boolean)
              : data.WatchPaths || [],
          })
        }
      >
        Save deployment settings
      </Button>
    </fieldset>
  );
}

function DeploymentIdentity({
  data,
  identity,
  onChange,
}: {
  data: DeploymentSettingsData;
  identity: number;
  onChange: (value: number) => void;
}) {
  const options = data.IdentityOptions || [];
  return (
    <div className="space-y-2">
      <label className="block max-w-lg">
        Deployment identity
        <select
          className="form-control mt-1"
          value={identity}
          required
          disabled={!options.length}
          data-cy="git-deployment-identity"
          onChange={(e) => onChange(Number(e.target.value))}
        >
          <option value={0} disabled>
            {options.length ? 'Select a Portainer user' : 'No eligible users'}
          </option>
          {options.map(({ ID, Username }) => (
            <option key={ID} value={ID}>
              {Username}
            </option>
          ))}
        </select>
      </label>
      <p className="text-sm">
        Choose a non-admin user with access to the Git source. Enforced roles
        need <code>stacks.view</code>, <code>git.deploy</code> and{' '}
        <code>stacks.deploy</code> on this stack, plus{' '}
        <code>credentials.use</code> for a shared Git credential. Portainer
        checks access before each deployment.
      </p>
      {data.LegacyMode && data.Mode === 'automatic' && (
        <Alert color={data.AutomationRestricted ? 'warn' : 'info'}>
          {data.AutomationRestricted
            ? 'Environment policy blocks legacy automatic updates. Select an identity and save to authorize this stack.'
            : 'This stack uses legacy automatic updates. Select an identity to manage automatic deployments here.'}
        </Alert>
      )}
      {!!data.IdentityID && !data.IdentityValid && (
        <Alert color="warn">
          Automatic deployment is blocked. Check the saved user’s access and
          stack settings, then save an eligible identity again.
        </Alert>
      )}
    </div>
  );
}
