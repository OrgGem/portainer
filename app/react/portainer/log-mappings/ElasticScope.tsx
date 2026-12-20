import { Replica } from './format';

const limit = 32;

export function validateSelection(available: Replica[], selected?: string[]) {
  if (!selected) return '';
  if (!selected.length)
    return 'Select at least one container or choose all replicas.';
  if (selected.length > limit) return `Choose up to ${limit} containers.`;
  if (selected.some((id) => !available.some((c) => c.ID === id)))
    return 'Remove unavailable containers before starting this export.';
  return '';
}

export function ElasticScope({
  available,
  selected,
  change,
}: {
  available: Replica[];
  selected?: string[];
  change: (ids?: string[]) => void;
}) {
  const unavailable = selected?.filter(
    (id) => !available.some((c) => c.ID === id)
  );
  const problem = validateSelection(available, selected);
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-3">
        <label>
          Elasticsearch containers
          <select
            className="form-control"
            value={selected ? 'selected' : 'all'}
            onChange={(e) =>
              change(e.target.value === 'selected' ? [] : undefined)
            }
          >
            <option value="all">All replicas in scope</option>
            <option value="selected">Selected containers</option>
          </select>
        </label>
        <span className="text-muted text-sm">
          {selected
            ? 'Selection uses Docker IDs. Select replacement containers after recreation.'
            : 'Includes future replicas in this scope.'}
        </span>
      </div>
      {selected && (
        <fieldset className="min-w-0 space-y-2">
          <legend className="text-sm">
            {selected.length} selected · up to {limit}
          </legend>
          <div className="grid max-h-48 gap-2 overflow-auto sm:grid-cols-2 xl:grid-cols-3">
            {available.map((container) => {
              const checked = selected.includes(container.ID);
              return (
                <label key={container.ID} className="flex items-center gap-2">
                  <input
                    type="checkbox"
                    checked={checked}
                    disabled={!checked && selected.length >= limit}
                    onChange={() =>
                      change(
                        checked
                          ? selected.filter((id) => id !== container.ID)
                          : [...selected, container.ID]
                      )
                    }
                  />
                  <span className="break-all">
                    {container.Name} <code>{container.ID.slice(0, 12)}</code>
                  </span>
                </label>
              );
            })}
            {unavailable?.map((id) => (
              <label key={id} className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked
                  onChange={() =>
                    change(selected.filter((item) => item !== id))
                  }
                />
                Unavailable <code>{id.slice(0, 12)}</code>
              </label>
            ))}
          </div>
          {problem && (
            <p className="text-danger" role="alert">
              {problem}
            </p>
          )}
        </fieldset>
      )}
    </div>
  );
}
