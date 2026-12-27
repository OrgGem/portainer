import { useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';

import { Button } from '@@/buttons';
import { Modal } from '@@/modals/Modal';

import {
  AccessData,
  nameOf,
  postAccess,
  Preview,
  Review,
  sources,
} from './access';
import styles from './AccessCenter.module.css';

interface Props {
  data: AccessData;
  current: Review;
  close(): void;
  applied(): Promise<void>;
}

export function AccessReview({ data, current, close, applied }: Props) {
  const [change, setChange] = useState({
    ...current.change,
    Revision: data.Revision,
  });
  const [reason, setReason] = useState('');
  const [ack, setAck] = useState(false);
  const preview = useQuery({
    queryKey: ['access-preview', change],
    queryFn: () => postAccess<Preview>('preview', change),
    retry: false,
    cacheTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  const result = preview.data;
  const apply = useMutation({
    mutationFn: () =>
      postAccess<Preview>('apply', {
        ...change,
        Token: result?.Token,
        Acknowledge: ack,
      }),
    onSuccess: applied,
  });
  const dirty = reason !== (change.Reason || '');
  const busy = apply.isLoading || preview.isFetching;
  const conflicts = (result?.Changes || [])
    .filter((c) => ['conflict', 'pending'].includes(c.Reason))
    .map((c) => {
      const domain =
        result?.Domain?.ID === c.EndpointID
          ? result.Domain
          : data.Domains.find((d) => d.ID === c.EndpointID);
      return {
        ...c,
        options: domain
          ? sources(data, domain, c.UserID, change).filter(
              (s) => s.role?.Enabled
            )
          : [],
      };
    })
    .filter((c) => c.options.length > 0);
  const canApply =
    !!result?.Token &&
    !dirty &&
    !busy &&
    !preview.isError &&
    !apply.isError &&
    (!result.RequiresAcknowledgement || ack) &&
    !conflicts.length;

  return (
    <Modal
      size="lg"
      aria-label="Review access changes"
      onDismiss={apply.isLoading ? undefined : close}
    >
      <Modal.Header title="Review access changes" />
      <Modal.Body>
        <div className={styles.center}>
          <h4>{current.label}</h4>
          {preview.isFetching && (
            <p role="status">Calculating access changes…</p>
          )}
          {(preview.isError || apply.isError) && (
            <div role="alert" className={styles.warning}>
              {String(preview.error || apply.error)}. If access has changed,
              cancel and reload saved settings.
            </div>
          )}
          {result && (
            <>
              {(result.Warnings || []).map((w) => (
                <p className={styles.warning} key={w}>
                  {w}
                </p>
              ))}
              {result.Domain && (
                <div className={styles.note}>
                  After this change · {result.Domain.Mode} ·{' '}
                  {(result.Domain.Endpoints || [])
                    .map((id) => nameOf(data.Environments, id))
                    .join(' + ')}
                </div>
              )}
              {(result.Changes || []).length ? (
                <div className={styles.scroll}>
                  <table aria-label="Access changes">
                    <thead>
                      <tr>
                        <th>User · Environment</th>
                        <th>Before</th>
                        <th>After</th>
                      </tr>
                    </thead>
                    <tbody>
                      {result.Changes?.map((c) => (
                        <tr key={c.EndpointID + '-' + c.UserID}>
                          <th scope="row">
                            {nameOf(data.Users, c.UserID)}
                            <small>
                              {nameOf(data.Environments, c.EndpointID)}
                            </small>
                          </th>
                          <td>{c.Before || 'No access'}</td>
                          <td>
                            {c.After || 'No access'}
                            <small>{c.Reason}</small>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              ) : (
                <p>
                  No current user role changes reported. Changes to permissions
                  and future group members can still affect access.
                </p>
              )}
              {conflicts.map((c) => (
                <div
                  key={c.EndpointID + '-' + c.UserID}
                  className={styles.warning}
                >
                  <label>
                    Choose one group for {nameOf(data.Users, c.UserID)} in{' '}
                    {nameOf(data.Environments, c.EndpointID)}
                    <select
                      className="form-control"
                      disabled={busy}
                      value=""
                      onChange={(e) => {
                        const remaining = (change.Selections || []).filter(
                          (s) =>
                            s.UserID !== c.UserID ||
                            s.EndpointID !== c.EndpointID
                        );
                        setAck(false);
                        apply.reset();
                        setChange({
                          ...change,
                          Selections: [
                            ...remaining,
                            {
                              UserID: c.UserID,
                              EndpointID: c.EndpointID,
                              TeamID: Number(e.target.value),
                            },
                          ],
                        });
                      }}
                    >
                      <option value="" disabled>
                        Select a source
                      </option>
                      {c.options.map(({ team, role }) => (
                        <option key={team.ID} value={team.ID}>
                          {team.Name} · {role?.Name}
                        </option>
                      ))}
                    </select>
                  </label>
                  <small>
                    Permissions are never combined. Your choice applies to this
                    user and environment only.
                  </small>
                </div>
              ))}
              {!!result.Automation?.length && (
                <section className={styles.warning}>
                  <h4>Automation impact</h4>
                  {result.Automation.map((item) => (
                    <p
                      key={
                        item.EndpointID +
                        '-' +
                        item.StackID +
                        '-' +
                        item.Kind +
                        '-' +
                        item.Name
                      }
                    >
                      {item.Name} · {item.Kind} · {item.Impact}
                    </p>
                  ))}
                </section>
              )}
              <label>
                Reason for the history (optional)
                <input
                  className="form-control"
                  value={reason}
                  maxLength={240}
                  disabled={busy}
                  onChange={(e) => {
                    setReason(e.target.value);
                    setAck(false);
                  }}
                />
              </label>
              {result.RequiresAcknowledgement && (
                <label className={styles.row}>
                  <input
                    type="checkbox"
                    checked={ack}
                    disabled={dirty || busy}
                    onChange={(e) => setAck(e.target.checked)}
                  />
                  I reviewed the access and automation impact
                </label>
              )}
            </>
          )}
        </div>
      </Modal.Body>
      <Modal.Footer>
        <Button
          data-cy="access-cancel"
          color="default"
          disabled={apply.isLoading}
          onClick={close}
        >
          Cancel
        </Button>
        {dirty || preview.isError || apply.isError ? (
          <Button
            data-cy="access-preview-again"
            disabled={busy}
            onClick={() => {
              apply.reset();
              setAck(false);
              if (dirty) setChange({ ...change, Reason: reason });
              else preview.refetch();
            }}
          >
            Update preview
          </Button>
        ) : (
          <Button
            data-cy="access-apply"
            disabled={!canApply}
            onClick={() => apply.mutate()}
          >
            {apply.isLoading ? 'Applying…' : 'Apply changes'}
          </Button>
        )}
      </Modal.Footer>
    </Modal>
  );
}
