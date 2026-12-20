export const deviceKinds = [
  'site',
  'rack',
  'switch',
  'router',
  'server',
  'external',
  'vpn',
] as const;
export const cableKinds = [
  'copper',
  'fiber',
  'wireless',
  'logical',
  'vpn',
] as const;
export type Point = { x: number; y: number };
export type Device = {
  id: string;
  kind: (typeof deviceKinds)[number];
  name: string;
  parentId: string;
  note: string;
  ports: { name: string; vlan: number }[];
};
export type Cable = {
  id: string;
  from: string;
  to: string;
  fromPort: string;
  toPort: string;
  kind: (typeof cableKinds)[number];
  label: string;
  vlan: number;
};
export type DiagramBody = {
  version: 1;
  name: string;
  environmentIds: number[];
  devices: Device[];
  links: Cable[];
  positions: Record<string, Point>;
};
export type Diagram = {
  id: string;
  ownerId: number;
  revision: number;
  access: 'private' | 'view' | 'edit';
  updatedAt: number;
  body: DiagramBody;
};
export type DiagramNode = {
  key: string;
  name: string;
  kind: Device['kind'] | 'host' | 'container' | 'network';
  subtitle: string;
  stale?: boolean;
  device?: Device;
};
export type Selection = { node: string } | { cable: string };
export type ExportGraph = {
  nodes: { key: string; name: string; kind: string; position?: Point }[];
  edges: { from: string; to: string; kind: string; label: string }[];
};
