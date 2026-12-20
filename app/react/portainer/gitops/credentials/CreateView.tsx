import { useCurrentStateAndParams } from '@uirouter/react';

import { useIsPureAdmin } from '@/react/hooks/useUser';

import { Alert } from '@@/Alert';
import { InlineLoader } from '@@/InlineLoader';
import { PageHeader } from '@@/PageHeader';

import { useCandidates } from './api';
import { CredentialForm } from './CredentialForm';
import { repository } from './providers';

export function CreateView() {
  const { params } = useCurrentStateAndParams();
  const isAdmin = useIsPureAdmin();
  const sourceId = params.sourceId ? Number(params.sourceId) : undefined;
  const title = sourceId ? 'Save as Git credential' : 'Add Git credential';
  return (
    <>
      <PageHeader
        title={title}
        breadcrumbs={[{ label: 'Git Credentials', link: '^' }, title]}
      />
      <div className="mx-4 mb-4">
        {isAdmin ? (
          <CreateContent sourceId={sourceId} />
        ) : (
          <Alert color="error">
            Only administrators can create Git credentials.
          </Alert>
        )}
      </div>
    </>
  );
}

function CreateContent({ sourceId }: { sourceId?: number }) {
  const candidates = useCandidates(sourceId !== undefined);
  if (sourceId === undefined) {
    return <CredentialForm />;
  }
  if (candidates.isLoading) {
    return <InlineLoader>Loading source...</InlineLoader>;
  }
  const item = candidates.data?.find((source) => source.id === sourceId);
  if (
    candidates.isError ||
    !item?.hasInline ||
    item.tlsSkipVerify ||
    !repository(item.url)
  ) {
    return (
      <Alert color="error">
        Select a verified HTTPS Git source with its own saved token to create a
        credential.
      </Alert>
    );
  }
  return <CredentialForm key={item.id} source={item} />;
}
