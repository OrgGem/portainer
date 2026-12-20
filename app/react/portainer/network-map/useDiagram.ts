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
};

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
      if (
        !row ||
        row.body.environmentIds.length !== environmentIds.length ||
        row.body.environmentIds.some((id) => !environmentIds.includes(id))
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
          'A newer revision exists. Reload it or save your changes as a private copy.'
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

  function change(next: DiagramBody) {
    if (busy || readOnly) return;
    setDraft({
      ...draft,
      body: next,
      undo: [...undo.slice(-29), body],
      redo: [],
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

  async function run(action: () => Promise<void>) {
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
      if (
        doc.body.environmentIds.length !== environmentIds.length ||
        doc.body.environmentIds.some((env) => !environmentIds.includes(env))
      ) {
        onOpen?.(doc);
      } else {
        setDraft(start(doc.body, doc));
      }
    });
  }

  async function save(copy = false, access = base?.access) {
    const next = { ...body, name: body.name.trim() };
    if (copy)
      next.name = `${Array.from(next.name).slice(0, 93).join('')} (copy)`;
    const invalid = validateDiagram(next);
    if (invalid) {
      setError(invalid);
      return false;
    }
    return run(async () => {
      const doc = await saveDiagram(
        next,
        copy ? undefined : base,
        copy ? 'private' : access
      );
      setDraft(start(doc.body, doc));
    });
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
