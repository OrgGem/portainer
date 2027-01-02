import { ImagesyncjobsItem } from '@api/types.gen';

import { Badge } from '@@/Badge';

const actions = {
  copy: ['info', 'Copy'],
  tag: ['success', 'Add tag only'],
  present: ['muted', 'Already there'],
  blocked: ['warn', 'Will be skipped'],
} as const;

export function willChange(item: ImagesyncjobsItem) {
  return item.Action === 'copy' || item.Action === 'tag';
}

export function PlanTable({ items }: { items: ImagesyncjobsItem[] }) {
  return (
    <table className="table-condensed table" data-cy="image-sync-plan">
      <thead>
        <tr>
          <th>Image</th>
          <th>Destination</th>
          <th>Action</th>
          <th>Details</th>
        </tr>
      </thead>
      <tbody>
        {items.map((item) => {
          const [type, label] =
            actions[item.Action as keyof typeof actions] ?? actions.blocked;
          return (
            <tr key={`${item.TargetID}/${item.ImageID}`}>
              <td className="break-all">{item.Tags?.join(', ')}</td>
              <td>{item.TargetName}</td>
              <td>
                <Badge type={type}>{label}</Badge>
              </td>
              <td>
                {item.Detail ||
                  (item.Action === 'copy' &&
                    `${item.SharedLayers} of ${item.Layers} layers are already there`)}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
