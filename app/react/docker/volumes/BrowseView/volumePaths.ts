// Match pkg/volumebrowser.ValidatePath. Keep the current browser directory
// separate so an absolute path in the input never changes the destination.
export function validatePath(parent: string, relative: string): string {
  if (!relative) {
    return 'Enter a relative path.';
  }
  const path = parent === '/' ? relative : `${parent.slice(1)}/${relative}`;
  const parts = path.split('/');
  const encoder = new TextEncoder();
  if (
    !parent.startsWith('/') ||
    parts.some((part) => !part || part === '.' || part === '..')
  ) {
    return 'Use a relative path without empty segments, . or ..';
  }
  if (/[\\:\p{Cc}]/u.test(path) || parts.some((part) => part.trim() !== part)) {
    return 'Avoid backslashes, colons, control characters and spaces at the start or end of a name.';
  }
  if (
    parts.length > 64 ||
    encoder.encode(path).length >= 4096 ||
    parts.some((part) => encoder.encode(part).length > 255)
  ) {
    return 'Use up to 64 levels, 255 bytes per name and 4096 bytes for the full path.';
  }
  return '';
}

export function validVolumeName(name: string) {
  return !!name && /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$/.test(name);
}

export interface VolumeWriteProps {
  endpointId: number;
  volumeId: string;
  nodeName?: string;
  relativePath: string;
  onComplete(): void;
}
