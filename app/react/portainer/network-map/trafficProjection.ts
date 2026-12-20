import type { Inventory, Resource } from './graph';
import type { Observed } from './observed';
import { routeActivity } from './observedProjection';

type Target = {
  StackID: number;
  CreationDate: number;
  Service: string;
  Address: string;
  Port: number;
  Weight: number;
  Canary: boolean;
  Backup: boolean;
  TLS: boolean;
};

const ruleNames = {
  compose: 'Compose ingress',
  http_shared: 'Shared HTTP proxy',
  http_dedicated: 'Dedicated HTTP proxy',
  tls_sni: 'TLS passthrough',
  tcp_dedicated: 'Dedicated TCP proxy',
};

type Rule = {
  ID: string;
  Kind: keyof typeof ruleNames;
  Address: string;
  Port: number;
  HTTPSPort: number;
  Host: string;
  Path: string;
  Maintenance: boolean;
  Redirect: boolean;
  AccessLog?: boolean;
  Targets: Target[];
};

export type Traffic = {
  Installed: boolean;
  Status: string;
  Revision: number;
  Created: number;
  NetworkMode: string;
  ContainerID: string;
  Routes: Rule[];
};

export function ruleName(rule: Rule) {
  if (rule.Kind === 'tls_sni') return `SNI · ${rule.Host}`;
  if (rule.Kind === 'tcp_dedicated')
    return `TCP · ${rule.Address}:${rule.Port}`;
  return `${rule.Host || '*'}${rule.Path || '/'}`;
}

function protocol(rule: Rule) {
  if (rule.Kind === 'tls_sni') return 'TLS';
  if (rule.Kind === 'tcp_dedicated') return 'TCP';
  return 'HTTP';
}

function socket(address: string, port: number) {
  return address.includes(':') ? `[${address}]:${port}` : `${address}:${port}`;
}

// A stack can be recreated with the same project name. Match the exact
// deployment and service, keeping ambiguous references unresolved.
function serviceIndex(input: Inventory) {
  const services = new Map<string, string>();
  input.nodes.forEach((node) => {
    const stack = node.managedStack;
    if (
      node.kind !== 'container' ||
      node.host.Id !== input.host.Id ||
      node.oneOff ||
      !stack ||
      !node.service ||
      !node.serviceName
    )
      return;
    const key = `${stack.ID}/${stack.CreationDate}/${node.serviceName}`;
    const previous = services.get(key);
    services.set(
      key,
      previous === undefined || previous === node.service ? node.service : ''
    );
  });
  return services;
}

// Always project the last applied configuration. The optional access log
// sample belongs to a route, never to an individual target or replica.
export function addTraffic(
  input: Inventory,
  traffic: Traffic,
  observed?: Observed
): Inventory {
  if (!traffic.Installed || !traffic.Routes.length) return input;
  const { host } = input;
  const nodes = [...input.nodes];
  const edges = [...input.edges];
  const references = [...input.references];
  let { missing } = input;
  const services = serviceIndex(input);
  const activity = observed && routeActivity(host.Id, traffic, observed);
  const resources = new Map<string, Resource>();
  const gateway = input.nodes.find(
    (node) =>
      node.kind === 'container' &&
      node.host.Id === host.Id &&
      node.id === traffic.ContainerID
  );
  const revision = `Last applied revision #${traffic.Revision}`;
  const snapshot = [
    revision,
    `Saved status · ${traffic.Status || 'Unknown'}`,
    ...(traffic.Created
      ? [
          `Revision created · ${new Date(traffic.Created * 1000).toLocaleString()}`,
        ]
      : []),
  ];

  function resource(
    kind: 'listener' | 'route' | 'external',
    id: string,
    name: string,
    summary: string,
    details: string[]
  ): Resource {
    const key = `${host.Id}/${kind}/${id}`;
    const found = resources.get(key);
    if (found) return found;
    const node = { key, kind, id, name, host, summary, details, address: '' };
    nodes.push(node);
    resources.set(key, node);
    return node;
  }

  const listeners = new Set<Resource>();
  function attach(rule: Rule, to: Resource, scheme: string, port: number) {
    if (!port) return;
    const bind = socket(rule.Address, port);
    const from = resource(
      'listener',
      `${scheme}/${bind}`,
      `${scheme} :${port}`,
      `${bind} · ${traffic.NetworkMode}`,
      [
        ...snapshot,
        gateway
          ? `Gateway container · ${gateway.state || 'Unknown'}`
          : 'Gateway container not found in Docker inventory',
      ]
    );
    if (gateway && !listeners.has(from)) {
      listeners.add(from);
      edges.push({
        from: gateway,
        to: from,
        kind: 'traffic',
        detail: `HAProxy · ${bind}`,
      });
    }
    const redirect = scheme === 'HTTP' && rule.Redirect;
    edges.push({
      from,
      to,
      kind: 'traffic',
      detail: redirect
        ? `HTTP 308 → HTTPS :${rule.HTTPSPort}`
        : `${scheme} · ${bind}`,
    });
  }

  traffic.Routes.forEach((rule) => {
    const label = ruleNames[rule.Kind];
    const from = resource(
      'route',
      rule.ID,
      ruleName(rule),
      rule.Maintenance ? 'Maintenance · HTTP 503' : label,
      [
        ...snapshot,
        `${label} · ${rule.ID}`,
        ...(rule.Redirect ? ['Redirect HTTP to HTTPS'] : []),
        ...(rule.AccessLog === undefined
          ? []
          : [`Access logging · ${rule.AccessLog ? 'On' : 'Off'}`]),
      ]
    );
    if (activity) from.activity = activity(rule);
    attach(rule, from, protocol(rule), rule.Port);
    attach(rule, from, 'HTTPS', rule.HTTPSPort);

    rule.Targets.forEach((target, index) => {
      if (rule.Kind === 'compose') {
        const id = `${target.StackID}/${target.CreationDate}/${target.Service}`;
        const address = services.get(id);
        const detail = [
          target.Canary ? 'Canary' : 'Primary',
          socket(target.Service, target.Port),
          `${target.Weight}%`,
          rule.Maintenance && 'Maintenance',
        ]
          .filter(Boolean)
          .join(' · ');
        if (!address) {
          missing += 1;
          from.details.push(`Unresolved stack #${target.StackID} · ${detail}`);
        } else {
          references.push({ from, address, kind: 'traffic', detail });
        }
        return;
      }
      const name = socket(target.Address, target.Port);
      const to = resource('external', name, name, 'External target', [
        revision,
      ]);
      const detail = [
        `Server ${index + 1}`,
        `Weight ${target.Weight}`,
        target.Backup && 'Backup',
        target.TLS && 'Upstream TLS',
      ]
        .filter(Boolean)
        .join(' · ');
      edges.push({ from, to, kind: 'traffic', detail });
    });
  });

  return { ...input, nodes, edges, references, missing };
}
