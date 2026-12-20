import { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { isAxiosError } from 'axios';

import { confirmDelete, confirmGenericDiscard } from '@@/modals/confirm';
import { usePreventFormExit } from '@@/form-components/usePreventFormExit';

import { Diagram, DiagramBody } from './diagram';
import {
  deleteDiagram,
  getDiagram,
  listDiagrams,
  saveDiagram,
} from './diagramApi';
import { validateDiagram } from './diagramValidation';
import { newDiagram } from './diagramGraph';

type Draft = {
  base?: Diagram;
  original: DiagramBody;
  body: DiagramBody;
  undo: DiagramBody[];
  redo: DiagramBody[];
  lastChange?: string;
};

export function pruneEnvironments(
  body: DiagramBody,
  allowedIds: number[]
): DiagramBody {
  const allowed = new Set(allowedIds.map(String));
  function keepKey(key: string) {
    const match = /^([1-9][0-9]*)\//.exec(key);
    return !match || allowed.has(match[1]);
  }
  return {
    ...body,
    environmentIds: allowedIds,
    links: body.links.filter((l) => keepKey(l.from) && keepKey(l.to)),
    positions: Object.fromEntries(
      Object.entries(body.positions).filter(([key]) => keepKey(key))
    ),
  };
}

function start(body: DiagramBody, base?: Diagram): Draft {
  return { base, original: body, body, undo: [], redo: [] };
}

export function useDiagram({
  userId,
  initial,
  active,
  editing,
  environmentIds,
  onDirty,
  onOpen,
}: {
  userId: number;
  initial?: Diagram;
  active: boolean;
  editing: boolean;
  environmentIds: number[];
  onDirty?: (dirty: boolean) => void;
  onOpen?: (diagram: Diagram) => void;
}) {
  const [draft, setDraft] = useState(() =>
    start(initial?.body || newDiagram(environmentIds), initial)
  );
  const { body, base, original, undo, redo } = draft;
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const library = useQuery({
    queryKey: ['network-map', userId, 'diagrams'],
    queryFn: ({ signal }) => listDiagrams(signal),
    enabled: active,
    retry: false,
    // Reopening the tab refreshes visibility even when the local draft remains mounted.
    onSuccess(summaries) {
      if (!base || busy) return;
      const row = summaries.find((d) => d.id === base.id);
      const isOwner = base.ownerId === userId;
      if (
        !row ||
        (!isOwner &&
          (row.body.environmentIds.length !== environmentIds.length ||
            row.body.environmentIds.some((id) => !environmentIds.includes(id))))
      ) {
        setDraft(start(newDiagram(environmentIds)));
        setError(
          'Diagram unavailable. Check your access to the diagram and its environments.'
        );
      } else if (row.revision > base.revision) {
        if (row.access !== base.access)
          setDraft((current) =>
            current.base?.id === base.id
              ? { ...current, base: { ...current.base, access: row.access } }
              : current
          );
        setError(
          !isOwner && row.access !== 'edit'
            ? 'Edit access was removed. Reload the diagram or save your changes as a private copy.'
            : 'A newer revision exists. Reload it or save your changes as a private copy.'
        );
      }
    },
    cacheTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  const owner = !base || base.ownerId === userId;
  const readOnly = !owner && base?.access !== 'edit';
  const dirty = body !== original;
  const pending = dirty || busy || editing;
  usePreventFormExit(() => pending);
  useEffect(() => onDirty?.(pending), [pending, onDirty]);

  function change(next: DiagramBody, coalesceKey?: string) {
    if (busy || readOnly) return;
    const coalesce =
      !!coalesceKey &&
      draft.lastChange === coalesceKey &&
      undo.length > 0;
    setDraft({
      ...draft,
      body: next,
      undo: coalesce ? undo : [...undo.slice(-29), body],
      redo: [],
      lastChange: coalesceKey,
    });
    setError('');
  }

  function travel(back: boolean) {
    if (busy || readOnly) return;
    const next = back ? undo.at(-1) : redo[0];
    if (!next) return;
    setDraft({
      ...draft,
      body: next,
      undo: back ? undo.slice(0, -1) : [...undo, body],
      redo: back ? [body, ...redo] : redo.slice(1),
      lastChange: undefined,
    });
    setError('');
  }

  function discard() {
    return !pending || confirmGenericDiscard();
  }

  async function create(imported?: DiagramBody) {
    if (busy || !(await discard())) return false;
    const blank = newDiagram(environmentIds);
    setDraft({ ...start(blank), body: imported || blank });
    setError('');
    return true;
  }

  async function run(
    action: () => Promise<void>,
    options?: { preserveDraftOnForbidden?: boolean; onForbidden?: () => void }
  ) {
    if (busy) return false;
    setBusy(true);
    setError('');
    try {
      await action();
      return true;
    } catch (err) {
      const status = isAxiosError(err) ? err.response?.status : undefined;
      if (status === 409) {
        setError(
          'A newer revision exists. Reload it or save your changes as a private copy.'
        );
      } else if (status === 403 && options?.preserveDraftOnForbidden) {
        options.onForbidden?.();
      } else if (status === 403 || status === 404) {
        setDraft(start(newDiagram(environmentIds)));
        setError(
          'Diagram unavailable. Check your access to the diagram and its environments.'
        );
      } else if (status === 413 || err instanceof RangeError) {
        setError('Diagram exceeds the 512 KiB limit.');
      } else {
        setError(
          'Unable to complete this operation. Check your connection and try again.'
        );
      }
      return false;
    } finally {
      setBusy(false);
      library.refetch();
    }
  }

  async function open(id: string) {
    if (!id || !(await discard())) return false;
    return run(async () => {
      const doc = await getDiagram(id);
      setDraft(start(doc.body, doc));
      if (
        doc.body.environmentIds.length !== environmentIds.length ||
        doc.body.environmentIds.some((env) => !environmentIds.includes(env))
      ) {
        onOpen?.(doc);
      }
    });
  }

  async function save(copy = false, access = base?.access) {
    let next = { ...body, name: body.name.trim() };
    if (copy) {
      const activeEnvs = next.environmentIds.filter((id) =>
        environmentIds.includes(id)
      );
      const targetEnvs = activeEnvs.length ? activeEnvs : environmentIds;
      if (
        targetEnvs.length !== next.environmentIds.length ||
        next.environmentIds.some((id) => !targetEnvs.includes(id))
      ) {
        next = pruneEnvironments(next, targetEnvs);
      }
      next.name = `${Array.from(next.name).slice(0, 93).join('')} (copy)`;
    }
    const invalid = validateDiagram(next);
    if (invalid) {
      setError(invalid);
      return false;
    }
    return run(
      async () => {
        const doc = await saveDiagram(
          next,
          copy ? undefined : base,
          copy ? 'private' : access
        );
        setDraft(start(doc.body, doc));
      },
      {
        preserveDraftOnForbidden: true,
        onForbidden: () => {
          if (!copy && !owner && base) {
            setDraft((current) =>
              current.base?.id === base.id
                ? { ...current, base: { ...current.base, access: 'view' } }
                : current
            );
            setError(
              'Edit access was removed. Reload the diagram or save your changes as a private copy.'
            );
          } else {
            setError(
              'Unable to save because one or more environments are unavailable. Update the environments or save a private copy.'
            );
          }
        },
      }
    );
  }

  async function remove() {
    if (
      !owner ||
      !base ||
      !(await confirmDelete(
        `Delete “${base.body.name}” and all its annotations? This cannot be undone.`
      ))
    )
      return false;
    return run(async () => {
      await deleteDiagram(base);
      setDraft(start(newDiagram(environmentIds)));
    });
  }
  return {
    body,
    base,
    busy,
    dirty,
    readOnly,
    owner,
    error,
    library,
    change,
    travel,
    canUndo: !!undo.length,
    canRedo: !!redo.length,
    create,
    save,
    open,
    remove,
  };
}
