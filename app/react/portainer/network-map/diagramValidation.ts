import { cableKinds, Device, deviceKinds, DiagramBody } from './diagram';

export const maxDiagramBytes = 512 * 1024;

const deviceId = /^[A-Za-z0-9_-]{1,64}$/;
const dockerKey =
  /^([1-9][0-9]*)\/(?:host|(?:network|container)\/[A-Za-z0-9_-]{1,128})$/;
const bodyFields = ['version', 'name', 'devices', 'links', 'positions'];

function hasFields(value: unknown, fields: string[]) {
  return (
    value !== null &&
    typeof value === 'object' &&
    !Array.isArray(value) &&
    Object.keys(value).length === fields.length &&
    fields.every((field) => Object.hasOwn(value, field))
  );
}

function text(
  value: unknown,
  limit: number,
  multiline = false
): value is string {
  return (
    typeof value === 'string' &&
    value.length <= limit * 2 &&
    Array.from(value).length <= limit &&
    !/[\p{Cc}\p{Cs}]/u.test(multiline ? value.replace(/[\r\n]/g, '') : value)
  );
}

function name(value: unknown, limit = 100) {
  return text(value, limit) && value.length > 0 && value.trim() === value;
}

function integer(value: number, max: number) {
  return Number.isInteger(value) && value >= 0 && value <= max;
}

export function validateDiagram(body: DiagramBody): string | undefined {
  return validateBody(body, true);
}

// Imported JSON follows the same fixed-depth schema as saved documents, with
// the additional restriction that all references must stay inside the file.
function validateBody(
  body: DiagramBody,
  allowDocker: boolean
): string | undefined {
  if (
    !hasFields(body, [...bodyFields, 'environmentIds']) ||
    body.version !== 1
  ) {
    return 'Expected a version 1 infrastructure diagram.';
  }
  if (!name(body.name))
    return 'Enter a diagram name of 1–100 characters without surrounding spaces.';

  const { environmentIds, devices, links, positions } = body;
  if (
    !Array.isArray(environmentIds) ||
    !environmentIds.length ||
    environmentIds.length > 32 ||
    environmentIds.some((id) => !Number.isSafeInteger(id) || id < 1) ||
    new Set(environmentIds).size !== environmentIds.length
  ) {
    return 'Choose between 1 and 32 distinct environments.';
  }
  if (
    !Array.isArray(devices) ||
    devices.length > 200 ||
    !Array.isArray(links) ||
    links.length > 500 ||
    !positions ||
    typeof positions !== 'object' ||
    Array.isArray(positions) ||
    Object.keys(positions).length > 1000
  ) {
    return 'Provide a list of up to 200 devices and 500 links, and an object with up to 1,000 positions.';
  }

  const byId = new Map<string, Device>();
  const ports = new Map<string, Set<string>>();
  for (const [index, device] of devices.entries()) {
    if (
      !hasFields(device, ['id', 'kind', 'name', 'parentId', 'note', 'ports']) ||
      typeof device.id !== 'string' ||
      !deviceId.test(device.id) ||
      byId.has(device.id) ||
      !deviceKinds.includes(device.kind) ||
      typeof device.parentId !== 'string'
    ) {
      return `Device ${index + 1} has invalid fields, an unknown type or a duplicate ID.`;
    }
    if (!name(device.name) || !text(device.note, 500, true)) {
      return `Device ${index + 1} needs a name of 1–100 characters without surrounding spaces and a note of up to 500 characters.`;
    }
    if (!Array.isArray(device.ports) || device.ports.length > 64) {
      return `Device ${index + 1} must provide a list of up to 64 ports.`;
    }
    const names = new Set<string>();
    for (const port of device.ports) {
      if (
        !hasFields(port, ['name', 'vlan']) ||
        !name(port.name, 32) ||
        names.has(port.name) ||
        !integer(port.vlan, 4094)
      ) {
        return `Device ${index + 1} needs unique port names of 1–32 characters and VLANs from 0 to 4094.`;
      }
      names.add(port.name);
    }
    ports.set(`device/${device.id}`, names);
    byId.set(device.id, device);
  }

  for (const device of devices) {
    if (device.parentId) {
      const kind = byId.get(device.parentId)?.kind;
      if (
        device.kind === 'site' ||
        (kind !== 'site' && (kind !== 'rack' || device.kind === 'rack'))
      ) {
        return 'A site must be at the top level. A rack can only belong to a site. Other devices can belong to a site or rack.';
      }
    }
  }

  const hosts = new Set(environmentIds.map(String));
  function validKey(key: string) {
    if (typeof key !== 'string') return false;
    if (ports.has(key)) return true;
    const match = allowDocker && dockerKey.exec(key);
    return !!match && hosts.has(match[1]);
  }

  const occupied = new Set<string>();
  const ids = new Set<string>();
  for (const [index, link] of links.entries()) {
    if (
      !hasFields(link, [
        'id',
        'from',
        'to',
        'fromPort',
        'toPort',
        'kind',
        'label',
        'vlan',
      ]) ||
      typeof link.id !== 'string' ||
      !deviceId.test(link.id) ||
      ids.has(link.id) ||
      !cableKinds.includes(link.kind) ||
      !text(link.label, 100) ||
      !integer(link.vlan, 4094)
    ) {
      return `Link ${index + 1} has invalid fields or a duplicate ID. Use a label of up to 100 characters and a VLAN from 0 to 4094.`;
    }
    if (!validKey(link.from) || !validKey(link.to) || link.from === link.to) {
      return `Link ${index + 1} must connect two different nodes in this diagram.`;
    }
    for (const [key, port] of [
      [link.from, link.fromPort],
      [link.to, link.toPort],
    ]) {
      if (port !== '' && !ports.get(key)?.has(port)) {
        return `Link ${index + 1} refers to a port that does not exist.`;
      }
      if (port && (link.kind === 'fiber' || link.kind === 'copper')) {
        const ref = `${key}/${port}`;
        if (occupied.has(ref))
          return `Link ${index + 1} uses a port already connected by a physical cable.`;
        occupied.add(ref);
      }
    }
    ids.add(link.id);
  }

  for (const [key, point] of Object.entries(positions)) {
    if (
      !validKey(key) ||
      !hasFields(point, ['x', 'y']) ||
      !integer(point.x, 100000) ||
      !integer(point.y, 100000)
    ) {
      return 'Positions must reference nodes in this diagram and use whole numbers from 0 to 100,000.';
    }
  }

  return undefined;
}

// JSON.parse silently keeps the last duplicate property. Check keys before
// parsing, allowing at most root → devices → device → ports → port.
function checkStructure(source: string) {
  const scopes: Set<string>[] = [];
  for (let i = 0; i < source.length; i++) {
    const token = source[i];
    if (token === '{' || token === '[') {
      if (scopes.length === 5)
        throw new Error('The file is nested too deeply for version 1.');
      scopes.push(new Set());
    } else if (token === '}' || token === ']') {
      scopes.pop();
    } else if (token === '"') {
      const start = i++;
      while (i < source.length && source[i] !== '"') {
        i += source[i] === '\\' ? 2 : 1;
      }
      const end = i + 1;
      while (/\s/.test(source[i + 1])) i++;
      if (source[i + 1] === ':') {
        const scope = scopes.at(-1);
        const key = JSON.parse(source.slice(start, end));
        if (!scope || scope.has(key))
          throw new Error('The file contains a duplicate or misplaced field.');
        scope.add(key);
      }
    }
  }
}

export function parseDiagramImport(input: string, environmentIds: number[]) {
  if (new TextEncoder().encode(input).byteLength > maxDiagramBytes) {
    throw new Error('Choose a JSON file of up to 512 KiB.');
  }

  let value: Omit<DiagramBody, 'environmentIds'>;
  try {
    checkStructure(input);
    value = JSON.parse(input);
  } catch (err) {
    if (!(err instanceof SyntaxError)) throw err;
    throw new Error('The file is not valid JSON.', { cause: err });
  }
  if (!hasFields(value, bodyFields)) {
    throw new Error(
      'Choose a version 1 diagram with only a name, devices, links and positions.'
    );
  }
  const body = { ...value, environmentIds };
  const error = validateBody(body, false);
  if (error) throw new Error(error);
  return body;
}
