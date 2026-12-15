export const measures = {
  cpu: 'CPU cores',
  memory: 'Working set',
  rx: 'Network RX',
  tx: 'Network TX',
  read: 'Block read',
  write: 'Block write',
};
export type Measure = keyof typeof measures;
export type Workload = {
  id: string;
  name: string;
  project: string;
  service: string;
  state: string;
  usage: ({ at: string } & Record<Measure, number | null>) | null;
};
export type Batch = {
  accounting?: boolean;
  sampledAt: string;
  containers: Workload[];
};

export function running(row: Workload) {
  return row.state === 'running' || row.state === 'unhealthy';
}

// A partial service cannot be ranked against complete services.
export function top(rows: Workload[], by: Measure, services: boolean) {
  const groups = new Map<string, Workload[]>();
  for (const item of rows.filter(running)) {
    const key =
      services && item.service && item.project
        ? JSON.stringify([item.project, item.service])
        : item.id;
    const members = groups.get(key) || [];
    members.push(item);
    groups.set(key, members);
  }
  return Array.from(groups, ([key, members]) => {
    const [first] = members;
    const values = members.map((m) => m.usage?.[by]);
    const name =
      services && first.service && first.project
        ? `${first.project} / ${first.service}`
        : first.name;
    return {
      key,
      name,
      members,
      value: values.every((v) => typeof v === 'number')
        ? values.reduce<number>((a, b) => a + (b ?? 0), 0)
        : null,
    };
  })
    .filter((g): g is typeof g & { value: number } => g.value !== null)
    .sort((a, b) => b.value - a.value || a.name.localeCompare(b.name));
}
