import { ExternalLink } from 'lucide-react';

import {
  Environment,
  EnvironmentId,
} from '@/react/portainer/environments/types';

import { Badge } from '@@/Badge';
import { Link } from '@@/Link';

import { ImageStatus } from './useBrowserImages';

const statuses = {
  available: { label: 'Available', type: 'success' },
  missing: { label: 'Missing', type: 'warn' },
  unsupported: { label: 'Unsupported image', type: 'warn' },
  denied: { label: 'Access denied', type: 'warn' },
  unverified: { label: 'Unable to verify', type: 'warn' },
  checking: { label: 'Checking…', type: 'muted' },
} as const;

export function BrowserImageAvailability({
  environments,
  sourceId,
  statusFor,
}: {
  environments: Environment[];
  sourceId: EnvironmentId;
  statusFor(id: EnvironmentId): ImageStatus | undefined;
}) {
  return (
    <div className="mb-4 max-h-64 overflow-auto">
      <table className="table-hover mb-0 table">
        <caption className="text-left">Browser image availability</caption>
        <thead>
          <tr>
            <th scope="col">Environment</th>
            <th scope="col">Image status</th>
            <th scope="col">Action</th>
          </tr>
        </thead>
        <tbody>
          {environments.map(({ Id, Name }) => {
            const status = statusFor(Id) ?? 'checking';
            const { label, type } = statuses[status];
            return (
              <tr key={Id}>
                <th scope="row" className="break-all font-normal">
                  {Name}
                  {Id === sourceId && (
                    <span className="text-muted"> (source)</span>
                  )}
                </th>
                <td>
                  <Badge type={type}>{label}</Badge>
                </td>
                <td>
                  {(status === 'missing' || status === 'unsupported') && (
                    <Link
                      to="docker.images"
                      params={{ endpointId: Id }}
                      target="_blank"
                      rel="noopener noreferrer"
                      aria-label={`Open Images in ${Name}`}
                      data-cy={`remote-browser-images-${Id}`}
                    >
                      Open Images{' '}
                      <ExternalLink
                        size={12}
                        className="pointer-events-none"
                        aria-hidden
                      />
                    </Link>
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
