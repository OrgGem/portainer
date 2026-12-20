import { Format, field, sensitivePath, validate } from './format';

export interface ElasticContext {
  environmentId: number;
  stackId: number;
}

export function initialElasticFormat(parser: string): Format {
  const first =
    parser === 'access'
      ? field('app.status', 200)
      : parser === 'postgres'
        ? field('app.status')
        : field('level');
  return { Codec: 'JSONL', Separator: ',', Fields: [first] };
}

// Keep these restrictions aligned with Definition.ValidateElasticMapping.
// The metadata is derived by the collector, never from an application field.
export function validateElasticFormat(format: Format) {
  if (format.Codec !== 'JSONL' || format.Separator !== ',')
    return 'Elasticsearch documents require JSONL with the default separator.';
  const issue = validate(format);
  if (issue) return issue;
  for (const f of format.Fields.filter((item) => item.Enabled)) {
    if (sensitivePath.test(f.Name))
      return `Choose a non-sensitive Elasticsearch field name for “${f.Name}”.`;
    if (
      f.Name.startsWith('_') ||
      ['environment_id', 'stack_id', 'portainer_event_id'].includes(f.Name) ||
      (['service', 'container_name', 'container_id', 'stream'].includes(
        f.Name
      ) &&
        (f.Source !== f.Name || f.Type !== 'string'))
    )
      return `“${f.Name}” is reserved for Elasticsearch metadata. Choose another output name.`;
  }
  return '';
}

export function elasticDocument(
  { environmentId, stackId }: ElasticContext,
  data: Record<string, unknown>,
  projected: { names: string[]; values: unknown[] },
  pretty: boolean
) {
  return JSON.stringify(
    {
      ...Object.fromEntries(
        projected.names.map((name, i) => [name, projected.values[i]])
      ),
      '@timestamp': data.timestamp,
      environment_id: environmentId,
      stack_id: stackId,
      service: stackId ? data.service : 'standalone',
      container_id: data.container_id,
      container_name: data.container_name,
      stream: data.stream,
    },
    null,
    pretty ? 2 : 0
  );
}
