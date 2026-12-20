import { RefreshCw } from 'lucide-react';

import { useIsPureAdmin } from '@/react/hooks/useUser';

import { Button } from '@@/buttons';
import { FormControl } from '@@/form-components/FormControl';
import { PortainerSelect } from '@@/form-components/PortainerSelect';
import { Link } from '@@/Link';

import { useGitCredentials } from '../../credentials/api';
import { matchesRepository } from '../../credentials/providers';

interface Props {
  url: string;
  value?: number;
  onChange(id?: number): void;
  error?: string;
}

export function SavedCredentialSelector({
  url,
  value,
  onChange,
  error,
}: Props) {
  const isAdmin = useIsPureAdmin();
  const query = useGitCredentials();
  const matches = (query.data ?? []).filter((item) =>
    matchesRepository(item, url)
  );
  const options = matches.map((item) => ({
    value: item.id,
    label: `${item.name} (${item.username})${item.status === 'expired' ? ' — expired' : ''}`,
    disabled: item.status === 'expired',
  }));
  // A shared source can be visible without permission to reuse its credential.
  if (value && !matches.some((item) => item.id === value)) {
    options.push({
      value,
      label: `Current credential #${value}`,
      disabled: true,
    });
  }

  return (
    <FormControl
      inputId="source-credential"
      label="Git credential"
      required
      errors={error}
    >
      <div className="flex flex-wrap items-center gap-2">
        <div className="min-w-[180px] flex-1">
          <PortainerSelect<number | undefined>
            options={options}
            value={value}
            onChange={(id) => onChange(id ?? undefined)}
            inputId="source-credential"
            data-cy="source-credential"
            placeholder="Select a saved credential"
            isLoading={query.isLoading}
            noOptionsMessage={() => 'No matching credentials'}
          />
        </div>
        <Button
          icon={RefreshCw}
          color="default"
          disabled={query.isFetching}
          aria-label="Refresh credentials"
          title="Refresh credentials"
          data-cy="refresh-source-credentials"
          onClick={() => query.refetch()}
        />
        {isAdmin && (
          <Link
            to="portainer.gitops.credentials.new"
            options={{ inherit: false }}
            target="_blank"
            rel="noopener noreferrer"
            data-cy="add-source-credential"
          >
            Add credential
          </Link>
        )}
      </div>
      <span className="text-muted mt-1 text-sm">
        {query.isError
          ? 'Unable to load credentials. Refresh to try again.'
          : 'Only credentials matching the HTTPS server and repository scope are available. TLS verification is required.'}
      </span>
    </FormControl>
  );
}
