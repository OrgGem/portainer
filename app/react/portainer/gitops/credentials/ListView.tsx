import { KeyRound } from 'lucide-react';
import { useState } from 'react';

import { useIsPureAdmin } from '@/react/hooks/useUser';

import { Alert } from '@@/Alert';
import { Badge } from '@@/Badge';
import { AddButton } from '@@/buttons';
import { Input } from '@@/form-components/Input';
import { Link } from '@@/Link';
import { PageHeader } from '@@/PageHeader';
import { StatusSummaryBar } from '@@/StatusSummaryBar/StatusSummaryBar';
import { Widget } from '@@/Widget';

import { GitCredential, useGitCredentials } from './api';
import { providerName } from './providers';

const statuses = {
  expired: { label: 'Expired', color: 'error', badge: 'danger' },
  error: { label: 'Source error', color: 'error', badge: 'danger' },
  expiring: { label: 'Expiring soon', color: 'warning', badge: 'warn' },
  healthy: { label: 'Healthy', color: 'success', badge: 'success' },
  unknown: { label: 'Unknown', color: 'gray', badge: 'muted' },
} as const;

export function CredentialStatus({ status }: Pick<GitCredential, 'status'>) {
  const { badge, label } = statuses[status] ?? statuses.unknown;
  return <Badge type={badge}>{label}</Badge>;
}

export function ListView() {
  const isAdmin = useIsPureAdmin();
  const { data: credentials = [], isLoading, isError } = useGitCredentials();
  const [search, setSearch] = useState('');
  const [status, setStatus] = useState<string | null>(null);
  const query = search.trim().toLowerCase();
  const items = credentials.filter(
    (c) =>
      (!status || status === c.status) &&
      [c.name, c.provider, c.serverUrl, c.username, ...c.scopes].some((value) =>
        value.toLowerCase().includes(query)
      )
  );
  const segments = Object.entries(statuses).map(([key, { label, color }]) => ({
    key,
    label,
    color,
    count: credentials.filter((c) => c.status === key).length,
  }));

  return (
    <>
      <PageHeader title="Git Credentials" breadcrumbs="Git Credentials" reload>
        {isAdmin && (
          <div className="ml-auto">
            <AddButton data-cy="add-git-credential">Add credential</AddButton>
          </div>
        )}
      </PageHeader>
      <div className="mx-4 mb-4 space-y-4">
        <StatusSummaryBar
          total={credentials.length}
          segments={segments}
          value={status}
          onChange={setStatus}
          isLoading={isLoading}
        />
        <Widget>
          <Widget.Title
            title="Git credentials"
            icon={KeyRound}
            subtitle={
              isAdmin
                ? 'Reuse one account across Git sources. Rotate its token here to update all linked repositories.'
                : 'Select a shared credential when configuring a Git source.'
            }
          />
          <Widget.Body loading={isLoading}>
            <Input
              type="search"
              className="mb-3 max-w-md"
              aria-label="Search credentials"
              placeholder="Search by name, server, username or scope"
              data-cy="git-credentials-search"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
            {isError && (
              <Alert color="error">
                Unable to load Git credentials. Reload to try again.
              </Alert>
            )}
            {!isError && items.length === 0 && (
              <p className="text-muted">
                {credentials.length
                  ? 'No matching credentials.'
                  : 'No Git credentials available.'}
              </p>
            )}
            {!!items.length && (
              <div className="overflow-x-auto">
                <table
                  className="table-hover table text-sm"
                  aria-label="Git credentials"
                >
                  <thead>
                    <tr>
                      <th>Name</th>
                      <th>Git server</th>
                      <th>Username</th>
                      <th>Scope</th>
                      <th>Status</th>
                      <th>Expires</th>
                      {isAdmin && <th>Sources / Workflows</th>}
                    </tr>
                  </thead>
                  <tbody>
                    {items.map((c) => (
                      <tr key={c.id}>
                        <td>
                          <Link
                            to=".item"
                            params={{ credentialId: c.id }}
                            data-cy={`credential-${c.id}`}
                            className="font-semibold"
                          >
                            {c.name}
                          </Link>
                        </td>
                        <td>
                          {providerName(c.provider)}
                          <div className="text-muted">{c.serverUrl}</div>
                        </td>
                        <td>{c.username}</td>
                        <td className="max-w-xs break-words">
                          {c.scopes.join(', ') || 'All repositories'}
                        </td>
                        <td>
                          <CredentialStatus status={c.status} />
                        </td>
                        <td>{c.expiresAt || 'No expiry'}</td>
                        {isAdmin && (
                          <td>
                            <Link
                              to=".item"
                              params={{ credentialId: c.id, tab: 'usage' }}
                              data-cy={`usage-${c.id}`}
                            >
                              {c.sources.length} / {c.workflows.length}
                            </Link>
                          </td>
                        )}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Widget.Body>
        </Widget>
      </div>
    </>
  );
}
