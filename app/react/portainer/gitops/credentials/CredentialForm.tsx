import { FormEvent, useEffect, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { useRouter } from '@uirouter/react';
import { isAxiosError } from 'axios';
import { KeyRound, PlugZap } from 'lucide-react';

import { notifySuccess } from '@/portainer/services/notifications';

import { Alert } from '@@/Alert';
import { Button, LoadingButton } from '@@/buttons';
import { DeleteButton } from '@@/buttons/DeleteButton';
import { FormControl } from '@@/form-components/FormControl';
import { Input, Select } from '@@/form-components/Input';
import { Link } from '@@/Link';
import { Widget } from '@@/Widget';

import { AccessFields } from './AccessFields';
import {
  Candidate,
  credentialQueryKeys,
  CredentialPayload,
  GitCredential,
  useDeleteCredential,
  useSaveCredential,
  useTestCredential,
} from './api';
import {
  matchesRepository,
  providers,
  repository,
  validScope,
  validServer,
} from './providers';
import { TestResults } from './TestResults';

interface Props {
  credential?: GitCredential;
  source?: Candidate;
}

function initialSettings({ credential, source }: Props): CredentialPayload {
  const repo = source && repository(source.url);
  const provider = repo
    ? (providers.find((p) => p.url === repo.origin)?.value ?? 'generic')
    : providers[0].value;
  return {
    name: credential?.name ?? source?.name ?? '',
    provider: credential?.provider ?? provider,
    serverUrl: credential?.serverUrl ?? repo?.origin ?? providers[0].url,
    username: credential?.username ?? source?.username ?? '',
    scopes: credential?.scopes ?? (repo ? [repo.path] : []),
    expiresAt: credential?.expiresAt ?? '',
    userAccesses: credential?.userAccesses ?? [],
    teamAccesses: credential?.teamAccesses ?? [],
    version: credential?.version,
    sourceId: source?.id,
  };
}

export function CredentialForm({ credential, source }: Props) {
  const router = useRouter();
  const queryClient = useQueryClient();
  const [settings, setSettings] = useState(() =>
    initialSettings({ credential, source })
  );
  const [scopesText, setScopesText] = useState(settings.scopes.join(', '));
  const [repoUrl, setRepoUrl] = useState('');
  const [token, setToken] = useState('');
  const [dirty, setDirty] = useState(false);
  const [staleConflict, setStaleConflict] = useState(false);

  useEffect(() => {
    if (!credential || credential.version === settings.version) {
      return;
    }
    if (!dirty) {
      const latest = initialSettings({ credential });
      setSettings(latest);
      setScopesText(latest.scopes.join(', '));
      setStaleConflict(false);
    } else {
      setStaleConflict(true);
    }
  }, [credential, dirty, settings.version]);
  const scopes = scopesText
    .split(',')
    .map((s) =>
      s
        .trim()
        .replace(/\/$/, '')
        .replace(/\.git$/, '')
    )
    .filter(Boolean);
  const payload: CredentialPayload = {
    ...settings,
    scopes,
    name: settings.name.trim(),
    username: settings.username.trim(),
    serverUrl: settings.serverUrl.trim(),
    token: token || undefined,
  };
  const save = useSaveCredential(credential?.id, payload);
  const test = useTestCredential(credential?.id, payload);
  const remove = useDeleteCredential(credential?.id ?? 0);
  const busy = save.isLoading || test.isLoading || remove.isLoading;
  const locked = !!credential || !!source;
  const linked = !!credential?.sources.length;
  const targets = source ? [source] : (credential?.sources ?? []);
  const serverError = !!payload.serverUrl && !validServer(payload.serverUrl);
  const scopeError =
    (!!scopesText.trim() && !scopes.length) ||
    scopes.some((scope) => !validScope(scope));
  const outOfScope = targets.some(
    (item) => !matchesRepository(payload, item.url)
  );
  const repoError = !!repoUrl && !matchesRepository(payload, repoUrl);
  const usernameError = settings.username.includes(':');
  const missingToken = !locked && !token.trim();
  const invalid =
    serverError ||
    scopeError ||
    outOfScope ||
    missingToken ||
    usernameError ||
    !payload.name ||
    !payload.username ||
    !payload.serverUrl ||
    (!!token && !token.trim());
  const canTest = !invalid && !repoError && (!!repoUrl || !!targets.length);
  const action = credential
    ? token
      ? 'Rotate token'
      : 'Save changes'
    : 'Create credential';

  return (
    <form className="form-horizontal space-y-4" onSubmit={handleSubmit}>
      {credential && staleConflict && (
        <Alert color="warn" title="Credential updated elsewhere">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span>
              This credential changed on the server (version{' '}
              {credential.version}). Reload the latest settings before saving
              your changes.
            </span>
            <Button
              type="button"
              color="secondary"
              size="small"
              data-cy="reload-git-credential"
              onClick={reloadLatest}
            >
              Reload latest
            </Button>
          </div>
        </Alert>
      )}
      {source && (
        <Alert color="info" title={`Link ${source.name}`}>
          Portainer will test the saved token against {source.url} and replace
          the source’s inline token with a link to this credential. The token
          stays on the server.
        </Alert>
      )}
      <Widget>
        <Widget.Title
          title="Git account"
          icon={KeyRound}
          subtitle="Use a personal access token with read access to the repositories you need."
        />
        <Widget.Body>
          <fieldset disabled={busy}>
            <FormControl label="Name" inputId="credential-name" required>
              <Input
                id="credential-name"
                data-cy="credential-name"
                value={settings.name}
                placeholder="Platform read access"
                required
                onChange={(e) => update({ name: e.target.value })}
              />
            </FormControl>
            <FormControl
              label="Provider"
              inputId="credential-provider"
              required
            >
              <Select
                id="credential-provider"
                data-cy="credential-provider"
                value={settings.provider}
                options={providers}
                onChange={(e) => changeProvider(e.target.value)}
              />
            </FormControl>
            <FormControl
              label="Git server"
              inputId="credential-server"
              required
              errors={
                serverError &&
                'Enter an HTTPS origin without a path or embedded credentials.'
              }
            >
              <Input
                type="url"
                id="credential-server"
                data-cy="credential-server"
                value={settings.serverUrl}
                readOnly={locked}
                placeholder="https://git.example.com"
                required
                onChange={(e) => update({ serverUrl: e.target.value })}
              />
              <span className="small text-muted">
                {locked
                  ? 'To use another server, create a separate credential.'
                  : 'Enter the HTTPS origin, including a port if needed. Self-hosted servers are supported.'}
              </span>
            </FormControl>
            <FormControl
              label="Username"
              inputId="credential-username"
              errors={usernameError && 'Enter a username without a colon.'}
              required
            >
              <Input
                id="credential-username"
                data-cy="credential-username"
                autoComplete="off"
                value={settings.username}
                required
                onChange={(e) => update({ username: e.target.value })}
              />
            </FormControl>
            {!source && (
              <FormControl
                label={
                  credential ? 'New access token' : 'Personal access token'
                }
                inputId="credential-token"
                required={!credential}
              >
                <Input
                  id="credential-token"
                  data-cy="credential-token"
                  type="password"
                  autoComplete="new-password"
                  value={token}
                  placeholder={
                    credential
                      ? 'Leave blank to keep the saved token'
                      : 'Enter a personal access token'
                  }
                  required={!credential}
                  onChange={(e) => {
                    test.reset();
                    setDirty(true);
                    setToken(e.target.value);
                  }}
                />
                {linked && (
                  <span className="small text-muted">
                    Rotation affects {targets.length} linked sources and{' '}
                    {credential?.workflows.length} workflows. All linked
                    repositories must pass the connection test before saving.
                  </span>
                )}
              </FormControl>
            )}
            <FormControl label="Expiration date" inputId="credential-expiry">
              <Input
                id="credential-expiry"
                data-cy="credential-expiry"
                type="date"
                className="max-w-xs"
                value={settings.expiresAt}
                onChange={(e) => update({ expiresAt: e.target.value })}
              />
              <span className="small text-muted">
                Optional. Enter the token’s last valid day in UTC. An expiry
                warning appears 14 days in advance.
              </span>
            </FormControl>
            <FormControl
              label="Repository scope"
              inputId="credential-scopes"
              errors={
                scopeError &&
                'Enter comma-separated namespaces or repository paths without a leading slash.'
              }
            >
              <Input
                id="credential-scopes"
                data-cy="credential-scopes"
                value={scopesText}
                placeholder="platform, tools/service-api"
                onChange={(e) => {
                  test.reset();
                  setDirty(true);
                  setScopesText(e.target.value);
                }}
              />
              <span className="small text-muted">
                Enter comma-separated namespaces or repository paths. Leave
                blank to allow all repositories on this server.
              </span>
            </FormControl>
            {outOfScope && (
              <Alert color="warn">
                The server and repository scope must include every linked
                source. Check the usage list before narrowing access.
              </Alert>
            )}
          </fieldset>
        </Widget.Body>
      </Widget>
      <Widget>
        <Widget.Title
          title="Test connection"
          icon={PlugZap}
          subtitle={
            source
              ? 'Check read access to the original repository before linking it.'
              : targets.length
                ? 'Leave the URL blank to test all linked repositories.'
                : 'Enter an HTTPS repository URL to check read access before saving.'
          }
        />
        <Widget.Body>
          <FormControl
            label="Repository URL"
            inputId="credential-test-url"
            errors={
              repoError &&
              'Use an HTTPS repository URL on this server within the allowed scope.'
            }
          >
            <div className="flex flex-wrap gap-2">
              <Input
                id="credential-test-url"
                data-cy="credential-test-url"
                className="min-w-0 flex-1"
                type="url"
                placeholder={
                  source?.url ?? 'https://git.example.com/group/repo.git'
                }
                disabled={busy}
                readOnly={!!source}
                value={source?.url ?? repoUrl}
                onChange={(e) => {
                  test.reset();
                  setRepoUrl(e.target.value.trim());
                }}
              />
              <LoadingButton
                type="button"
                color="secondary"
                disabled={!canTest || busy}
                data-cy="test-git-credential"
                isLoading={test.isLoading}
                loadingText="Testing..."
                onClick={() => test.mutate(repoUrl)}
              >
                Test connection
              </LoadingButton>
            </div>
          </FormControl>
          {test.data && <TestResults result={test.data} />}
        </Widget.Body>
      </Widget>
      <AccessFields access={settings} disabled={busy} onChange={update} />
      <div className="flex flex-wrap items-center gap-2">
        <LoadingButton
          type="submit"
          data-cy="save-git-credential"
          disabled={busy || invalid}
          isLoading={save.isLoading}
          loadingText="Saving..."
        >
          {action}
        </LoadingButton>
        <Button
          as={Link}
          color="default"
          props={{ to: '^' }}
          data-cy="cancel-git-credential"
        >
          Cancel
        </Button>
        {credential && (
          <div className="ml-auto flex items-center gap-2">
            {linked && (
              <span className="small text-muted">
                Unlink all sources before deleting.
              </span>
            )}
            <DeleteButton
              type="button"
              disabled={busy || linked}
              data-cy="delete-git-credential"
              isLoading={remove.isLoading}
              confirmMessage={`Delete Git credential "${credential.name}"?`}
              onConfirmed={() =>
                remove.mutate(undefined, {
                  onSuccess: () => finish('Git credential deleted'),
                })
              }
            >
              Delete credential
            </DeleteButton>
          </div>
        )}
      </div>
    </form>
  );

  function update(values: Partial<CredentialPayload>) {
    test.reset();
    setDirty(true);
    setSettings((previous) => ({ ...previous, ...values }));
  }

  function reloadLatest() {
    if (!credential) {
      return;
    }
    test.reset();
    const latest = initialSettings({ credential });
    setSettings(latest);
    setScopesText(latest.scopes.join(', '));
    setToken('');
    setDirty(false);
    setStaleConflict(false);
  }

  function changeProvider(provider: string) {
    const autoFill =
      !locked && providers.some((p) => p.url === settings.serverUrl);
    update({
      provider,
      serverUrl: autoFill
        ? (providers.find((p) => p.value === provider)?.url ?? '')
        : settings.serverUrl,
    });
  }

  function handleSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (busy || invalid) {
      return;
    }
    save.mutate(undefined, {
      onSuccess: () =>
        finish(
          credential ? 'Git credential updated' : 'Git credential created'
        ),
      onError: (err) => {
        if (isAxiosError(err) && err.response?.status === 409) {
          setStaleConflict(true);
          queryClient.invalidateQueries(credentialQueryKeys);
        }
      },
    });
  }

  function finish(message: string) {
    notifySuccess('Success', message);
    router.stateService.go('portainer.gitops.credentials');
  }
}
