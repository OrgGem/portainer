import { useState } from 'react';
import { GitBranch } from 'lucide-react';

import { notifySuccess } from '@/portainer/services/notifications';

import { Alert } from '@@/Alert';
import { Badge } from '@@/Badge';
import { LoadingButton } from '@@/buttons';
import { Checkbox } from '@@/form-components/Checkbox';
import { Input } from '@@/form-components/Input';
import { Widget } from '@@/Widget';

import {
  Candidate,
  GitCredential,
  useAssignCredential,
  useCandidates,
} from './api';
import { matchesRepository } from './providers';
import { TestResults } from './TestResults';

export function Assignment({ credential }: { credential: GitCredential }) {
  const candidates = useCandidates();
  const eligible = (candidates.data ?? []).filter(
    (c) =>
      c.credentialId !== credential.id &&
      !c.tlsSkipVerify &&
      matchesRepository(credential, c.url)
  );

  return (
    <Widget>
      <Widget.Title
        title="Assign sources"
        icon={GitBranch}
        subtitle="Only sources within this credential’s scope are shown. Preview tests each connection without changing any source."
      />
      <Widget.Body loading={candidates.isLoading}>
        {candidates.isError && (
          <Alert color="error">Unable to load Git sources.</Alert>
        )}
        {!candidates.isError && !eligible.length && (
          <p className="text-muted">
            No other sources match this server and scope.
          </p>
        )}
        {!!eligible.length && (
          <AssignmentForm credential={credential} candidates={eligible} />
        )}
      </Widget.Body>
    </Widget>
  );
}

export function AssignmentForm({
  credential,
  candidates,
}: {
  credential: GitCredential;
  candidates: Candidate[];
}) {
  const [search, setSearch] = useState('');
  const [selected, setSelected] = useState<number[]>([]);
  const assign = useAssignCredential(credential);
  const query = search.trim().toLowerCase();
  const visible = candidates.filter((c) =>
    [c.name, c.url, c.username].some((v) => v?.toLowerCase().includes(query))
  );
  const selectedItems = candidates.filter((c) => selected.includes(c.id));
  const selectedIds = selectedItems.map((c) => c.id);
  const visibleIds = visible.map((c) => c.id);
  const allVisible =
    !!visible.length && visible.every((c) => selectedIds.includes(c.id));
  const previewMatches =
    !!assign.variables?.dryRun &&
    !!assign.data?.success &&
    sameIds(assign.variables.sourceIds, selectedIds);
  const preview = previewMatches;
  const expired = credential.status === 'expired';

  return (
    <div className="space-y-3">
      {expired && (
        <Alert color="warn">
          Renew this credential before assigning new sources.
        </Alert>
      )}
      <Input
        type="search"
        className="max-w-md"
        aria-label="Search sources"
        placeholder="Search by source, repository or username"
        data-cy="search-credential-sources"
        value={search}
        onChange={(e) => setSearch(e.target.value)}
      />
      <div className="max-h-96 overflow-auto">
        <table
          className="table-hover table text-sm"
          aria-label="Available Git sources"
        >
          <thead>
            <tr>
              <th>
                <Checkbox
                  id="credential-select-all"
                  data-cy="credential-select-all"
                  label="Select visible"
                  disabled={assign.isLoading || !visible.length || expired}
                  checked={allVisible}
                  indeterminate={
                    !allVisible && visible.some((c) => selected.includes(c.id))
                  }
                  onChange={(e) => toggle(visibleIds, e.target.checked)}
                />
              </th>
              <th>Repository</th>
              <th>Current authentication</th>
            </tr>
          </thead>
          <tbody>
            {visible.map((c) => (
              <tr key={c.id}>
                <td>
                  <Checkbox
                    id={`credential-source-${c.id}`}
                    data-cy={`credential-source-${c.id}`}
                    checked={selected.includes(c.id)}
                    disabled={assign.isLoading || expired}
                    label={c.name}
                    onChange={(e) => toggle([c.id], e.target.checked)}
                  />
                </td>
                <td className="break-all">{c.url}</td>
                <td>
                  <Badge type={c.hasInline ? 'warn' : 'muted'}>
                    {authenticationLabel(c)}
                  </Badge>{' '}
                  {c.username}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {!visible.length && <p>No matching sources.</p>}
      </div>
      {assign.data && (assign.variables?.dryRun || !assign.data.success) && (
        <TestResults result={assign.data} />
      )}
      {preview && (
        <Alert color="warn">
          Applying replaces the current authentication for all{' '}
          {selectedIds.length} selected sources, including any inline tokens. If
          a connection fails, no changes will be made.
        </Alert>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <span>{selectedIds.length} selected</span>
        <LoadingButton
          type="button"
          data-cy="preview-assignment"
          loadingText="Testing..."
          disabled={assign.isLoading || !selectedIds.length || expired}
          isLoading={assign.isLoading && !!assign.variables?.dryRun}
          color="secondary"
          onClick={() =>
            assign.mutate({ sourceIds: selectedIds, dryRun: true })
          }
        >
          Preview assignment
        </LoadingButton>
        <LoadingButton
          type="button"
          data-cy="apply-assignment"
          loadingText="Applying..."
          disabled={!preview || assign.isLoading || !selectedIds.length || expired}
          isLoading={assign.isLoading && !assign.variables?.dryRun}
          onClick={apply}
        >
          Apply assignment
        </LoadingButton>
      </div>
    </div>
  );

  function toggle(ids: number[], checked: boolean) {
    assign.reset();
    const valid = new Set(candidates.map((c) => c.id));
    setSelected((current) => {
      const kept = current.filter((id) => valid.has(id));
      return checked
        ? Array.from(new Set([...kept, ...ids]))
        : kept.filter((id) => !ids.includes(id));
    });
  }

  function apply() {
    assign.mutate(
      { sourceIds: selectedIds, dryRun: false },
      {
        onSuccess(result) {
          if (result.success) {
            setSelected([]);
            notifySuccess(
              'Success',
              'Git credential assigned to selected sources'
            );
          }
        },
      }
    );
  }
}

function sameIds(left: number[] | undefined, right: number[]) {
  if (!left || left.length !== right.length) {
    return false;
  }
  const set = new Set(left);
  return right.every((id) => set.has(id));
}

function authenticationLabel(c: Candidate) {
  if (c.credentialId) {
    return `Credential #${c.credentialId}`;
  }
  return c.hasInline ? 'Inline token' : 'None';
}
