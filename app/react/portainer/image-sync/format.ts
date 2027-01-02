import { filesize } from 'filesize';

import { ImagesyncjobsItem } from '@api/types.gen';

export function formatBytes(bytes = 0) {
  return filesize(bytes, { base: 10, round: 1 }) as string;
}

// Tags that can be given to a copy: not untagged, and not a digest reference.
export function usableTags(tags: string[] = []) {
  return tags.filter((tag) => !tag.includes('@') && !tag.includes('<none>'));
}

export function percentDone({
  Status,
  Sent = 0,
  Total = 0,
}: ImagesyncjobsItem) {
  if (Status === 'done') {
    return 100;
  }
  if (!Total) {
    return undefined;
  }
  // Loading still follows the last byte.
  return Math.min(99, Math.floor((Sent / Total) * 100));
}

export function transferText(item: ImagesyncjobsItem, now: number) {
  const { Status, Wire = 0, Sent = 0, Total = 0, Started = 0 } = item;
  if (!Wire) {
    return Status === 'running' && item.Action === 'copy' ? 'Preparing…' : '';
  }
  const elapsed = (item.Finished || now) - Started;
  const parts = [
    Total
      ? `${formatBytes(Math.min(Sent, Total))} of ${formatBytes(Total)}`
      : formatBytes(Sent || Wire),
    `${formatBytes(Wire)} over the network`,
  ];
  if (elapsed > 0) {
    parts.push(`${formatBytes(Wire / elapsed)}/s on average`);
  }
  if (Status === 'running' && Total && Sent >= Total) {
    parts.push('loading on the destination…');
  }
  return parts.join(' · ');
}
