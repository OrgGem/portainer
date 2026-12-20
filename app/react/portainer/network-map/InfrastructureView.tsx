import { useMemo, useState } from 'react';
import {
  Cable,
  Copy,
  FilePlus2,
  LayoutGrid,
  Lock,
  Plus,
  Redo2,
  RotateCw,
  Save,
  Share2,
  Trash2,
  Undo2,
} from 'lucide-react';

import { useCopy } from '@@/buttons/CopyButton/useCopy';

import { Diagram, DiagramBody, Selection } from './diagram';
import type { Host, Inventory, LocalLink, Resource } from './graph';
import { browserCables, diagramGraph } from './diagramGraph';
import { pruneEnvironments, useDiagram } from './useDiagram';
import {
  InfrastructureCanvas,
  infrastructurePositions,
} from './InfrastructureCanvas';
import { InfrastructureInspector } from './InfrastructureInspector';
import { DiagramImport } from './DiagramImport';
import { DiagramExport } from './DiagramExport';
import styles from './InfrastructureView.module.css';

type Props = {
  active: boolean;
  initial?: Diagram;
  hosts: Host[];
  inventories: Inventory[];
  localLinks: LocalLink[];
  userId: number;
  onDirty?: (dirty: boolean) => void;
  onOpen?: (diagram: Diagram) => void;
  onReveal: (resource: Resource) => void;
};

const accessNames = {
  private: 'Private',
  view: 'Shared · View',
  edit: 'Shared · Edit',
};

export function InfrastructureView(props: Props) {
  const {
    hosts,
    inventories,
    localLinks,
    onReveal,
    userId,
    active,
    initial,
    onOpen,
    onDirty,
  } = props;
  const [editing, setEditing] = useState(false);
  const environmentIds = hosts.map((h) => h.Id);
  const editor = useDiagram({
    userId,
    active,
    initial,
    onOpen,
    onDirty,
    editing,
    environmentIds,
  });
  const { body, base, owner, readOnly, busy, dirty, library } = editor;
  const missingEnvironments = owner
    ? body.environmentIds.filter((id) => !environmentIds.includes(id))
    : [];
  const [selection, select] = useState<Selection>();
  const [mode, setMode] = useState<'inspect' | 'device' | 'cable'>('inspect');
  const [sharing, setSharing] = useState(false);
  const [generation, reset] = useState(0);
  const { nodes, visible, stale } = useMemo(
    () => diagramGraph(body, hosts, inventories),
    [body, hosts, inventories]
  );
  const imported = useMemo(
    () => browserCables(localLinks, nodes, body.links),
    [localLinks, nodes, body.links]
  );
  const graph = useMemo(() => {
    const positions = infrastructurePositions(
      visible,
      body.links,
      body.positions
    );
    return {
      nodes: visible
        .filter((n) => !n.stale)
        .map(({ key, name, kind }) => ({
          key,
          name,
          kind,
          position: positions[key],
        })),
      edges: body.links.filter(
        (l) => !stale.some((n) => n.key === l.from || n.key === l.to)
      ),
    };
  }, [visible, body, stale]);
  const target =
    selection && 'node' in selection
      ? inventories
          .flatMap((i) => i.nodes)
          .find((n) => n.key === selection.node)
      : undefined;
  function inspect(next?: Selection) {
    setMode('inspect');
    select(next);
  }
  function restart(ok: boolean) {
    if (!ok) return;
    inspect();
    setSharing(false);
    reset((i) => i + 1);
  }
  function change(next: DiagramBody, focus?: Selection) {
    editor.change(next);
    inspect(focus);
  }

  return (
    <section
      className={styles.editor}
      aria-label="Infrastructure diagram"
      aria-busy={busy}
    >
      <div className={styles.tools}>
        <select
          aria-label="Open diagram"
          value=""
          disabled={busy || library.isLoading}
          onChange={(e) => editor.open(e.target.value).then(restart)}
        >
          <option value="" disabled>
            {library.isLoading ? 'Loading diagrams…' : 'Open diagram'}
          </option>
          {library.data?.map((d) => (
            <option key={d.id} value={d.id}>
              {d.body.name} · {accessNames[d.access]} · #
              {d.body.environmentIds.join(', #')}
            </option>
          ))}
        </select>
        <button
          type="button"
          disabled={busy}
          onClick={() => editor.create().then(restart)}
        >
          <FilePlus2 size={15} /> New
        </button>
        <input
          className={styles.name}
          aria-label="Diagram name"
          maxLength={100}
          disabled={readOnly || busy}
          value={body.name}
          onChange={(e) =>
            editor.change({ ...body, name: e.target.value }, 'name')
          }
        />
        <span className={styles.status} role="status">
          {base?.access === 'private' || !base ? (
            <Lock size={13} />
          ) : (
            <Share2 size={13} />
          )}
          {accessNames[base?.access || 'private']} ·{' '}
          {base ? `Rev ${base.revision}` : 'Draft'}
          {readOnly && ' · View only'}
          {dirty && ' · Unsaved'}
          {editing && ' · Finish editing to save'}
        </span>
        {!readOnly && (
          <button
            className={styles.save}
            type="button"
            disabled={editing || busy || (!!base && !dirty)}
            onClick={() => editor.save()}
          >
            <Save size={15} /> Save
          </button>
        )}
        {base && (
          <>
            <button
              type="button"
              aria-expanded={sharing}
              disabled={busy}
              onClick={() => setSharing(!sharing)}
            >
              <Share2 size={15} /> Share
            </button>
            <button
              type="button"
              title="Reload saved revision"
              aria-label="Reload diagram"
              disabled={busy}
              onClick={() => editor.open(base.id).then(restart)}
            >
              <RotateCw size={15} />
            </button>
            <button
              type="button"
              title="Save a private copy"
              aria-label="Save private copy"
              disabled={busy || editing}
              onClick={() => editor.save(true).then(restart)}
            >
              <Copy size={15} />
            </button>
            {owner && (
              <button
                type="button"
                title="Delete diagram"
                aria-label="Delete diagram"
                disabled={busy}
                onClick={() => editor.remove().then(restart)}
              >
                <Trash2 size={15} />
              </button>
            )}
          </>
        )}
      </div>
      {sharing && base && (
        <Sharing
          key={`${base.id}-${base.access}`}
          diagram={base}
          owner={owner}
          busy={busy || editing}
          dirty={dirty}
          save={(access) => editor.save(false, access)}
        />
      )}
      <div className={styles.tools}>
        {!readOnly && (
          <>
            <button
              type="button"
              aria-pressed={mode === 'device'}
              disabled={busy}
              onClick={() => setMode('device')}
            >
              <Plus size={15} /> Add device
            </button>
            <button
              type="button"
              aria-pressed={mode === 'cable'}
              disabled={busy || nodes.length < 2}
              onClick={() => setMode('cable')}
            >
              <Cable size={15} /> Add cable
            </button>
            <button
              type="button"
              title="Undo"
              aria-label="Undo"
              disabled={busy || !editor.canUndo}
              onClick={() => {
                editor.travel(true);
                inspect();
              }}
            >
              <Undo2 size={15} />
            </button>
            <button
              type="button"
              title="Redo"
              aria-label="Redo"
              disabled={busy || !editor.canRedo}
              onClick={() => {
                editor.travel(false);
                inspect();
              }}
            >
              <Redo2 size={15} />
            </button>
            <button
              type="button"
              disabled={busy || !Object.keys(body.positions).length}
              onClick={() => change({ ...body, positions: {} })}
            >
              <LayoutGrid size={15} /> Auto layout
            </button>
            {!!imported.length && (
              <button
                type="button"
                disabled={busy}
                onClick={() =>
                  change({ ...body, links: [...body.links, ...imported] })
                }
              >
                Copy browser links ({imported.length})
              </button>
            )}
          </>
        )}
        {target && (
          <button type="button" onClick={() => onReveal(target)}>
            Show in Networks
          </button>
        )}
        <span className={styles.key}>
          <i /> Documented <i /> Docker
        </span>
        <DiagramImport
          environmentIds={environmentIds}
          onImport={(next) => editor.create(next).then(restart)}
        />
        <DiagramExport graph={graph} body={body} />
      </div>
      {library.isError && (
        <div role="alert" className={styles.message}>
          Unable to list diagrams.{' '}
          <button type="button" onClick={() => library.refetch()}>
            Retry
          </button>
        </div>
      )}
      {editor.error && (
        <div role="alert" className={styles.message}>
          {editor.error}
        </div>
      )}
      {!!missingEnvironments.length && (
        <div role="alert" className={styles.message}>
          Referenced environment(s) #{missingEnvironments.join(', #')} are no
          longer available.{' '}
          <button
            type="button"
            disabled={busy}
            onClick={() =>
              editor.change(pruneEnvironments(body, environmentIds))
            }
          >
            Update to active environments
          </button>
        </div>
      )}
      {!!stale.length && (
        <div className={styles.message}>
          Stale references ({stale.length}). Refresh inventory or edit the
          affected links. Missing resources are excluded from exports.
        </div>
      )}
      <div className={styles.workspace} key={generation}>
        <InfrastructureCanvas
          nodes={visible}
          links={body.links}
          positions={body.positions}
          selection={selection}
          readOnly={readOnly || busy}
          onSelect={inspect}
          onMove={(key, position) =>
            editor.change({
              ...body,
              positions: { ...body.positions, [key]: position },
            })
          }
        />
        <InfrastructureInspector
          body={body}
          nodes={nodes}
          mode={mode}
          onMode={setMode}
          onEditingChange={setEditing}
          selection={selection}
          onSelect={inspect}
          onChange={change}
          readOnly={readOnly || busy}
        />
      </div>
    </section>
  );
}

function Sharing({
  diagram,
  owner,
  busy,
  dirty,
  save,
}: {
  diagram: Diagram;
  owner: boolean;
  busy: boolean;
  dirty: boolean;
  save: (access: Diagram['access']) => Promise<boolean>;
}) {
  const [access, setAccess] = useState(diagram.access);

  const url = new URL(
    `#!/network-map?diagramId=${encodeURIComponent(diagram.id)}`,
    document.baseURI
  ).href;
  const { handleCopy, copiedSuccessfully } = useCopy(url);
  return (
    <section aria-label="Share diagram" className={styles.share}>
      <div className={styles.tools}>
        {owner && (
          <>
            <select
              aria-label="Diagram access"
              disabled={busy}
              value={access}
              onChange={(e) => setAccess(e.target.value as Diagram['access'])}
            >
              <option value="private">Private · Only me</option>
              <option value="view">Administrators can view</option>
              <option value="edit">Administrators can edit</option>
            </select>
            <button
              type="button"
              disabled={busy || diagram.access === access}
              onClick={() => save(access)}
            >
              {dirty ? 'Save and update access' : 'Update access'}
            </button>
          </>
        )}
        <input
          aria-label="Diagram link"
          readOnly
          value={url}
          onFocus={(e) => e.target.select()}
        />
        <button type="button" onClick={handleCopy}>
          <Copy size={15} /> Copy link
        </button>
        <span role="status">{copiedSuccessfully && 'Link copied'}</span>
      </div>
      {diagram.access === 'private'
        ? 'Only you can open this link.'
        : 'Shared diagrams require administrator access to all linked environments.'}{' '}
      The link opens the saved revision, including notes. Copying it does not
      grant access.
    </section>
  );
}
