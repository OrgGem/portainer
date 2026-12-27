import { AccessData, Feature, Target } from './access';

export function featureLabel(feature: Feature) {
  const group = feature.Group.charAt(0).toUpperCase() + feature.Group.slice(1);
  return group + ' · ' + feature.Name;
}

// Keep both the role and resource limits closed under the server's dependency graph.
export function togglePermission(
  features: Feature[],
  current: string[],
  id: string,
  checked: boolean
) {
  const next = new Set(current);
  if (checked) {
    function add(key: string) {
      if (next.has(key)) return;
      const feature = features.find((f) => f.ID === key);
      if (!feature || feature.AdminOnly) return;
      next.add(key);
      feature.Requires?.forEach(add);
    }
    add(id);
  } else {
    function remove(key: string) {
      if (!next.delete(key)) return;
      features
        .filter((f) => f.Requires?.includes(key))
        .forEach((f) => remove(f.ID));
    }
    remove(id);
  }
  return Array.from(next);
}

export function normalizeTarget(target: Target): Target {
  return target.Kind === 'stack' || target.Kind === 'service'
    ? target
    : { Kind: target.Kind, ID: target.ID };
}

export function targetKey(t: Target) {
  return JSON.stringify([t.Kind, t.ID, t.EndpointID || 0, t.Service || '']);
}

export function targetName(data: AccessData, t: Target) {
  if (t.Kind === 'stack' || t.Kind === 'service') {
    const stack = data.Stacks.find(
      (s) => s.ID === Number(t.ID) && t.EndpointID === s.EndpointID
    );
    return (
      (stack?.Name || 'Stack #' + t.ID) + (t.Service ? ' / ' + t.Service : '')
    );
  }
  return t.Kind + ' · ' + t.ID;
}
