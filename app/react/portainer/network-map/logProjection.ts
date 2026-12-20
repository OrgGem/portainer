import type { Inventory, ManagedStack, Resource } from './graph';

export interface LogRule {
  ID: string;
  SourceID: string;
  Service: string;
  DestinationID: string;
  Kind: 'Host' | 'S3' | 'Loki' | 'Elasticsearch';
  Enabled: boolean;
  ContainerIDs?: string[];
  AppliedContainers?: string[] | null;
  Status: string;
}

export interface LogSnapshot {
  Managed: boolean;
  ContainerID: string;
  SyncState: string;
  AppliedRevision: number;
  DesiredRevision: number;
  LastVerified: number;
  Rules: LogRule[];
}

// Compose names are endpoint-local. An ambiguous name never establishes
// ownership, even if a route happens to reference one of the candidate IDs.
export function matchStacks(
  input: Inventory,
  stacks: ManagedStack[]
): Inventory {
  const projects = new Map<string, ManagedStack | undefined>();
  stacks.forEach((stack) => {
    projects.set(stack.Name, projects.has(stack.Name) ? undefined : stack);
  });
  const replacements = new Map<Resource, Resource>();
  const nodes = input.nodes.map((n) => {
    const managedStack = n.project && projects.get(n.project);
    if (!managedStack || n.kind !== 'container' || n.host.Id !== input.host.Id)
      return n;
    const copy = { ...n, managedStack };
    replacements.set(n, copy);
    return copy;
  });
  function replace(n: Resource) {
    return replacements.get(n) || n;
  }
  return {
    ...input,
    nodes,
    edges: input.edges.map((e) => ({
      ...e,
      from: replace(e.from),
      to: replace(e.to),
    })),
    references: input.references.map((r) => ({ ...r, from: replace(r.from) })),
  };
}

function sourceID(n: Resource) {
  if (n.kind !== 'container' || n.oneOff || n.excludeLogs) return undefined;
  if (!n.project) return 'container/' + n.id;
  const stack = n.managedStack;
  return stack && n.service
    ? `stack/${stack.ID}/${stack.CreationDate}`
    : undefined;
}

// One virtual pipeline per rule keeps sources on the same Vector instance
// from appearing to write to each other's destinations. Docker state and
// the last recorded config acknowledgement are independent observations.
export function addLogMappings(input: Inventory, logs: LogSnapshot): Inventory {
  const { host } = input;
  const nodes = [...input.nodes];
  const edges = [...input.edges];
  const sources = new Map<string, Resource[]>();
  input.nodes.forEach((n) => {
    if (n.host.Id !== host.Id) return;
    const id = sourceID(n);
    if (!id) return;
    const group = sources.get(id) || [];
    group.push(n);
    sources.set(id, group);
  });
  const container =
    logs.ContainerID &&
    nodes.find(
      (n) =>
        n.kind === 'container' &&
        n.id === logs.ContainerID &&
        n.host.Id === host.Id
    );
  const runtime = !logs.Managed
    ? 'Local export configuration'
    : container
      ? `Collector · ${container.name} · ${container.state || 'state unknown'}`
      : 'Collector not found in Docker inventory';
  const sync = logs.Managed
    ? [
        `Recorded sync · ${logs.SyncState || 'Unknown'}`,
        `Applied revision · ${logs.AppliedRevision || 'unconfirmed'}`,
        `Desired revision · ${logs.DesiredRevision || 'unknown'}`,
        logs.LastVerified
          ? `Last verified · ${new Date(logs.LastVerified * 1000).toLocaleString()}`
          : 'No verification recorded',
      ]
    : [];
  const destinations = new Map<string, Resource>();
  function overrideKey(r: LogRule, service: string) {
    return JSON.stringify([r.SourceID, r.DestinationID, service]);
  }
  const allOverrides = new Set(
    logs.Rules.filter((r) => r.Service).map((r) => overrideKey(r, r.Service))
  );
  const enabledOverrides = new Set(
    logs.Rules.filter((r) => r.Enabled && r.Service).map((r) =>
      overrideKey(r, r.Service)
    )
  );
  let missing = input.missing;
  logs.Rules.forEach((rule) => {
    if (!rule.ID || !rule.DestinationID) return;
    const overrides = rule.Enabled ? enabledOverrides : allOverrides;
    const selected = rule.ContainerIDs?.length
      ? new Set(rule.ContainerIDs)
      : undefined;
    const candidates = (sources.get(rule.SourceID) || []).filter(
      (n) => !selected || selected.has(n.id)
    );
    const members = candidates.filter((n) =>
      rule.Service
        ? n.serviceName === rule.Service
        : !n.serviceName || !overrides.has(overrideKey(rule, n.serviceName))
    );
    const overridden = !members.length && !!candidates.length && !rule.Service;
    if (!members.length && !overridden) missing += 1;
    const status = rule.Status || (rule.Enabled ? 'Enabled' : 'Draft');
    const applied = rule.AppliedContainers
      ? new Set(rule.AppliedContainers)
      : undefined;
    const running = members.filter((m) => m.running);
    const acknowledged = running.filter((m) => applied?.has(m.id)).length;
    const mismatched =
      applied &&
      (acknowledged !== running.length || applied.size !== acknowledged);
    const coverage = applied
      ? [
          `Last applied · ${acknowledged} of ${running.length} running sources`,
          ...(mismatched
            ? ['Mapping differs from current Docker inventory']
            : []),
        ]
      : logs.Managed && rule.Enabled
        ? ['No route acknowledgement available']
        : [];
    const pipeline: Resource = {
      host,
      kind: 'collector',
      address: '',
      id: rule.ID,
      key: `${host.Id}/collector/${rule.ID}`,
      name: `${logs.Managed ? 'Vector' : 'Export'} · ${rule.Service || (selected ? 'Selected containers' : rule.SourceID.startsWith('stack/') ? 'All services' : 'Container')}`,
      summary: `${rule.Kind} · ${status}`,
      ruleId: rule.ID,
      status,
      details: [
        runtime,
        ...(selected
          ? [
              `Selected containers · ${members.length} of ${selected.size} available`,
            ]
          : []),
        ...coverage,
        ...sync,
        `Rule · ${rule.ID}`,
        ...(!members.length
          ? [
              overridden
                ? 'Overridden by service-specific mappings'
                : 'Source unavailable in this environment',
            ]
          : []),
      ],
    };
    nodes.push(pipeline);
    let destination = destinations.get(rule.DestinationID);
    if (!destination) {
      destination = {
        host,
        kind: 'destination',
        address: '',
        id: rule.DestinationID,
        key: `${host.Id}/destination/${rule.DestinationID}`,
        name: rule.Kind + ' · ' + rule.DestinationID.slice(0, 8),
        summary: 'Log destination',
        details: [`Destination ID · ${rule.DestinationID}`],
      };
      destinations.set(rule.DestinationID, destination);
      nodes.push(destination);
    }
    members.forEach((from) =>
      edges.push({
        from,
        to: pipeline,
        kind: 'logs',
        detail: [
          status,
          rule.Service ||
            (selected ? 'Selected containers' : 'Default mapping'),
          applied &&
            (applied.has(from.id)
              ? 'In last applied revision'
              : 'Not in last applied revision'),
        ]
          .filter(Boolean)
          .join(' · '),
      })
    );
    edges.push({
      from: pipeline,
      to: destination,
      kind: 'logs',
      detail: `${rule.Kind} · ${status}`,
    });
  });
  return { ...input, nodes, edges, missing };
}
