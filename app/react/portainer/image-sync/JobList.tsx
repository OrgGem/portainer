import { History } from 'lucide-react';
import { useState } from 'react';

import { ImagesyncjobsJob } from '@api/types.gen';

import { isoDateFromTimestamp } from '@/portainer/filters/filters';

import { Button } from '@@/buttons';
import { ProgressBar } from '@@/ProgressBar';
import { TextTip } from '@@/Tip/TextTip';
import { Widget } from '@@/Widget';

import { percentDone, transferText } from './format';
import { isActive, useCancelImageSyncJob, useImageSyncJobs } from './queries';
import { StatusLabel } from './StatusLabel';

export function JobList() {
  const jobsQuery = useImageSyncJobs();
  const jobs = jobsQuery.data ?? [];

  return (
    <Widget>
      <Widget.Title icon={History} title="Progress and history" />
      <Widget.Body>
        {jobsQuery.isError && (
          <TextTip color="orange">
            Unable to refresh. The information below may be out of date.
          </TextTip>
        )}
        {jobsQuery.data && jobs.length === 0 && (
          <p className="text-muted m-0">No image has been synced yet.</p>
        )}
        <div className="space-y-3">
          {jobs.map((job) => (
            <Job
              key={job.ID}
              job={job}
              now={Math.floor(jobsQuery.dataUpdatedAt / 1000)}
            />
          ))}
        </div>
      </Widget.Body>
    </Widget>
  );
}

function Job({ job, now }: { job: ImagesyncjobsJob; now: number }) {
  const cancel = useCancelImageSyncJob();
  const items = job.Items ?? [];
  const active = isActive(job.Status);
  const finished = items.filter((item) => !isActive(item.Status)).length;
  // Only the first render decides, so that a job that was running stays open
  // after it ends and the admin keeps control of the others.
  const [initiallyOpen] = useState(active);

  return (
    <details
      open={initiallyOpen}
      className="rounded border border-solid border-gray-5 p-3 th-dark:border-gray-8"
    >
      <summary className="cursor-pointer">
        <StatusLabel status={job.Status} /> <strong>{job.SourceName}</strong> →{' '}
        {Array.from(new Set(items.map((item) => item.TargetName))).join(', ')}
        <span className="text-muted">
          {' '}
          · {finished}/{items.length} transfers ·{' '}
          {isoDateFromTimestamp(job.Created)} · {job.CreatedBy} · limit{' '}
          {job.BandwidthMBps} MB/s
        </span>
      </summary>

      <table className="table-condensed mt-3 table">
        <thead>
          <tr>
            <th>Image</th>
            <th>Destination</th>
            <th>Status</th>
            <th className="w-2/5">Progress</th>
          </tr>
        </thead>
        <tbody>
          {items.map((item) => {
            const percent = percentDone(item);
            return (
              <tr key={`${item.TargetID}/${item.ImageID}`}>
                <td className="break-all">{item.Tags?.join(', ')}</td>
                <td>{item.TargetName}</td>
                <td>
                  <StatusLabel status={item.Status} />
                </td>
                <td>
                  {item.Status === 'running' && percent !== undefined && (
                    <div className="flex items-center gap-2">
                      <ProgressBar
                        className="!mb-0 flex-1"
                        total={100}
                        steps={[{ value: percent, color: 'var(--ui-blue-8)' }]}
                      />
                      <span>{percent}%</span>
                    </div>
                  )}
                  <div className="text-muted text-xs">
                    {transferText(item, now)}
                  </div>
                  {item.Detail && (
                    <div
                      className={
                        item.Status === 'failed' ? 'text-danger' : 'text-muted'
                      }
                    >
                      {item.Detail}
                    </div>
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>

      {active && (
        <Button
          color="dangerlight"
          disabled={cancel.isLoading}
          onClick={() => cancel.mutate(job.ID ?? '')}
          data-cy={`image-sync-cancel-${job.ID}`}
        >
          Cancel this job
        </Button>
      )}
    </details>
  );
}
