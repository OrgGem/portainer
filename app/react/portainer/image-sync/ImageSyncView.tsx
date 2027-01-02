import { PageHeader } from '@@/PageHeader';

import { JobList } from './JobList';
import { SyncForm } from './SyncForm';

export function ImageSyncView() {
  return (
    <>
      <PageHeader title="Image sync" breadcrumbs="Image sync" reload />
      <div className="mx-4 space-y-4">
        <SyncForm />
        <JobList />
      </div>
    </>
  );
}
