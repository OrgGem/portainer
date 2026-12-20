import { GitBranch, History, KeyRound, Link2, Settings } from 'lucide-react';
import moment from 'moment';

import { useIdParam } from '@/react/hooks/useIdParam';
import { useIsPureAdmin } from '@/react/hooks/useUser';

import { Alert } from '@@/Alert';
import { InlineLoader } from '@@/InlineLoader';
import { Link } from '@@/Link';
import { PageHeader } from '@@/PageHeader';
import { Widget } from '@@/Widget';
import { WidgetTabs, useCurrentTabIndex } from '@@/Widget/WidgetTabs';

import { GitCredential, useGitCredentials } from './api';
import { Assignment } from './Assignment';
import { CredentialForm } from './CredentialForm';
import { CredentialStatus } from './ListView';
import { providerName } from './providers';

export function ItemView() {
  const id = useIdParam('credentialId');
  const query = useGitCredentials();
  const credential = query.data?.find((c) => c.id === id);
  const isAdmin = useIsPureAdmin();
  return (
    <>
      <PageHeader
        title={credential?.name ?? 'Credential'}
        breadcrumbs={[
          { label: 'Git Credentials', link: '^' },
          credential?.name ?? 'Credential',
        ]}
        reload
        loading={query.isFetching}
        onReload={() => {
          query.refetch();
        }}
      />
      <div className="mx-4 space-y-4 pb-4">
        {query.isLoading && <InlineLoader>Loading credential...</InlineLoader>}
        {!query.isLoading && (!credential || query.isError) && (
          <Alert color="error">
            This credential is unavailable. It may have been deleted or access
            may have changed.
          </Alert>
        )}
        {credential && !query.isError && (
          <>
            <Widget>
              <Widget.Title
                title={credential.name}
                icon={KeyRound}
                subtitle={`${providerName(credential.provider)} · ${credential.username} · ${credential.serverUrl}`}
              >
                <CredentialStatus status={credential.status} />
              </Widget.Title>
              <Widget.Body>
                <div className="flex flex-wrap gap-x-8 gap-y-2">
                  <span>
                    Scope: {credential.scopes.join(', ') || 'All repositories'}
                  </span>
                  <span>Expires: {credential.expiresAt || 'No expiry'}</span>
                </div>
              </Widget.Body>
            </Widget>
            {isAdmin && credential.canManage ? (
              <ManageCredential key={credential.id} credential={credential} />
            ) : (
              <Alert color="info">
                You can select this credential when configuring a Git source.
                Contact an administrator to change its settings.
              </Alert>
            )}
          </>
        )}
      </div>
    </>
  );
}

function ManageCredential({ credential }: { credential: GitCredential }) {
  const tabs = [
    {
      name: 'Settings',
      selectedTabParam: 'settings',
      icon: Settings,
      widget: <CredentialForm credential={credential} />,
    },
    {
      name: `Usage (${credential.sources.length})`,
      selectedTabParam: 'usage',
      icon: GitBranch,
      widget: <Usage credential={credential} />,
    },
    {
      name: 'Assign sources',
      selectedTabParam: 'assign',
      icon: Link2,
      widget: <Assignment key={credential.version} credential={credential} />,
    },
    {
      name: 'History',
      selectedTabParam: 'history',
      icon: History,
      widget: <Activity credential={credential} />,
    },
  ];
  const index = useCurrentTabIndex(tabs);

  return (
    <>
      <WidgetTabs tabs={tabs} currentTabIndex={index} useContainer={false} />
      {tabs[index].widget}
    </>
  );
}

function Usage({ credential }: { credential: GitCredential }) {
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <Widget>
        <Widget.Title
          title={`Sources (${credential.sources.length})`}
          subtitle="Edit a source to change or remove its credential."
        />
        <Widget.Body>
          {!credential.sources.length && <p>No sources linked.</p>}
          {credential.sources.map((c) => (
            <div className="mb-3" key={c.id}>
              <Link
                to="portainer.gitops.sources.item"
                params={{ sourceId: c.id, tab: 'settings' }}
                data-cy={`credential-link-source-${c.id}`}
              >
                {c.name}
              </Link>
              <div className="text-muted break-all">{c.url}</div>
            </div>
          ))}
        </Widget.Body>
      </Widget>
      <Widget>
        <Widget.Title
          title={`Workflows (${credential.workflows.length})`}
          subtitle="These workflows use a linked source."
        />
        <Widget.Body>
          {!credential.workflows.length && <p>No workflows linked.</p>}
          {credential.workflows.map((w) => (
            <div className="mb-3" key={w.id}>
              <Link
                to="portainer.gitops.workflows.item"
                params={{ workflowId: w.id }}
                data-cy={`credential-link-workflow-${w.id}`}
              >
                {w.name}
              </Link>
            </div>
          ))}
        </Widget.Body>
      </Widget>
    </div>
  );
}

function Activity({ credential }: { credential: GitCredential }) {
  return (
    <Widget>
      <Widget.Title title="Credential history" icon={History} />
      <Widget.Body>
        {!credential.history.length ? (
          <p>No events recorded.</p>
        ) : (
          <div className="overflow-x-auto">
            <table
              className="table-hover table"
              aria-label="Credential history"
            >
              <thead>
                <tr>
                  <th>Time</th>
                  <th>Action</th>
                  <th>User</th>
                </tr>
              </thead>
              <tbody>
                {[...credential.history]
                  .sort((a, b) => b.timestamp - a.timestamp)
                  .map((event, index) => (
                    <tr key={index}>
                      <td>{moment.unix(event.timestamp).format('LLL')}</td>
                      <td className="capitalize">
                        {event.action.replace(/[_-]/g, ' ')}
                      </td>
                      <td>
                        {event.userId ? `User #${event.userId}` : 'System'}
                      </td>
                    </tr>
                  ))}
              </tbody>
            </table>
          </div>
        )}
      </Widget.Body>
    </Widget>
  );
}
