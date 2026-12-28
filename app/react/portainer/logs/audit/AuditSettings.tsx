import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { Save } from 'lucide-react';

import { Button } from '@@/buttons';

import { auditError, submit } from './api';
import { Drawer, Notice, Segments, bytes } from './common';
import { Preview, Settings, Status } from './types';
import { Capture, Retention, invalidRetention } from './Policy';
import { Vector, invalidDestination } from './Vector';
import styles from './Audit.module.css';

const tabs = ['Capture', 'Retention', 'Vector'] as const;

export function AuditSettings({
  settings,
  status,
  onSaved,
  onClose,
  onReload,
}: {
  settings: Settings;
  status?: Status;
  onSaved(settings: Settings): void;
  onClose(): void;
  onReload(): void;
}) {
  const [draft, setDraft] = useState(settings);
  const [tab, setTab] = useState<(typeof tabs)[number]>('Capture');
  const [confirmClose, setConfirmClose] = useState(false);
  const preview = useMutation({
    mutationFn: () => submit<Preview>('retention/preview', draft),
  });
  const save = useMutation({
    mutationFn: () =>
      submit<Settings>('settings', {
        ...draft,
        previewToken: preview.data?.token,
      }),
    onSuccess: onSaved,
    onError: () => preview.reset(),
  });
  const dirty = JSON.stringify(draft) !== JSON.stringify(settings);
  const stale = draft.version !== settings.version;
  const shrinking =
    draft.activityDays < settings.activityDays ||
    draft.authenticationDays < settings.authenticationDays ||
    draft.quotaMiB < settings.quotaMiB;
  const busy = save.isLoading || preview.isLoading;
  const invalid =
    invalidRetention(draft) ||
    draft.destinations.some(invalidDestination) ||
    new Set(draft.destinations.map((d) => d.id)).size !==
      draft.destinations.length;
  const needsPreview = shrinking && !preview.data?.token;
  const failed = save.error || preview.error;

  function update(patch: Partial<Settings>) {
    setDraft({ ...draft, ...patch });
    preview.reset();
    save.reset();
    setConfirmClose(false);
  }

  function dismiss() {
    if (dirty && !confirmClose) setConfirmClose(true);
    else onClose();
  }

  return (
    <Drawer title="Audit settings" onClose={dismiss} busy={busy}>
      <fieldset className={styles.settings} disabled={busy}>
        <Segments
          label="Audit settings section"
          options={tabs}
          value={tab}
          onChange={setTab}
        />
        {tab === 'Capture' && <Capture draft={draft} onChange={update} />}
        {tab === 'Retention' && (
          <Retention draft={draft} status={status} onChange={update} />
        )}
        {tab === 'Vector' && (
          <Vector
            draft={draft}
            status={status}
            onChange={update}
            dirty={dirty}
          />
        )}
      </fieldset>
      <div className={styles.footer}>
        {invalid && (
          <Notice warning>
            {invalidRetention(draft)
              ? 'Check the limits in Retention.'
              : 'Check the required fields and unique destination IDs in Vector.'}
          </Notice>
        )}
        {shrinking && !preview.data && (
          <Notice warning>
            Reducing retention or quota can permanently delete local records,
            including events waiting for Vector. Preview cleanup before saving.
          </Notice>
        )}
        {preview.data && (
          <Notice warning>
            <strong>Cleanup preview</strong>
            <p>
              {preview.data.files || 0} files ·{' '}
              {preview.data.unknown
                ? 'Unknown number of'
                : preview.data.count || 0}{' '}
              records · {bytes(preview.data.bytes)}
            </p>
            <p>
              Unsent to Vector —{' '}
              {preview.data.unknown ? 'Unknown' : preview.data.unsent || 0}
            </p>
            Confirming permanently removes eligible local files. This preview
            expires in five minutes.
          </Notice>
        )}
        {(failed || stale) && (
          <Notice warning>
            {stale ? 'Settings changed while editing.' : auditError(failed)}{' '}
            <Button
              color="link"
              onClick={onReload}
              data-cy="audit-reload-settings"
            >
              Discard draft and reload
            </Button>
          </Notice>
        )}
        {confirmClose ? (
          <div className={styles.row} role="alert">
            Discard unsaved changes?
            <Button
              color="default"
              onClick={() => setConfirmClose(false)}
              data-cy="audit-keep"
            >
              Keep editing
            </Button>
            <Button color="danger" onClick={onClose} data-cy="audit-discard">
              Discard
            </Button>
          </div>
        ) : (
          <div className={styles.row}>
            <Button
              data-cy="audit-save-settings"
              icon={Save}
              disabled={busy || invalid || !dirty || stale}
              color={shrinking && preview.data ? 'danger' : 'primary'}
              onClick={() => (needsPreview ? preview.mutate() : save.mutate())}
            >
              {busy
                ? 'Working…'
                : needsPreview
                  ? 'Preview cleanup'
                  : shrinking
                    ? 'Confirm cleanup and save'
                    : 'Save settings'}
            </Button>
            <Button
              data-cy="audit-cancel-settings"
              color="default"
              onClick={dismiss}
              disabled={busy}
            >
              Cancel
            </Button>
            <small>Server-wide · Revision {draft.version}</small>
          </div>
        )}
      </div>
    </Drawer>
  );
}
