export type Filter = {
  from: string;
  to: string;
  q: string;
  actor: string;
  actorId: string;
  actorType: string;
  environmentId: string;
  stackId: string;
  containerId: string;
  category: string;
  action: string;
  result: string;
  correlationId: string;
  origin: string;
  method: string;
};

export function dateValue(date: Date) {
  const value = new Date(date.valueOf() - date.getTimezoneOffset() * 60000);
  return value.toISOString().slice(0, 10);
}

export function recent(days: number, now = new Date()) {
  const first = new Date(now);
  first.setDate(first.getDate() - days + 1);
  return { from: dateValue(first), to: dateValue(now) };
}

export function initialFilter(actorId = ''): Filter {
  return {
    ...recent(7),
    q: '',
    actor: '',
    actorId,
    actorType: '',
    environmentId: '',
    stackId: '',
    containerId: '',
    category: '',
    action: '',
    result: '',
    correlationId: '',
    origin: '',
    method: '',
  };
}

export function interval({ from, to }: Pick<Filter, 'from' | 'to'>) {
  const start = new Date(`${from}T00:00:00`);
  const end = new Date(`${to}T00:00:00`);
  end.setDate(end.getDate() + 1);
  const seconds = (end.getTime() - start.getTime()) / 1000;
  if (
    !Number.isFinite(seconds) ||
    seconds <= 0 ||
    seconds > 31 * 86400 ||
    start.getTime() <= 0
  )
    return undefined;
  return { from: start.getTime() / 1000, to: end.getTime() / 1000 };
}

export function toQuery({ from, to, ...fields }: Filter) {
  const params: Record<string, string> = {};
  Object.entries(fields).forEach(([key, value]) => {
    if (value.trim()) params[key] = value.trim();
  });
  return { ...params, ...interval({ from, to }) };
}
