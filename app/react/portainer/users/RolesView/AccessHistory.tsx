import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { saveAs } from 'file-saver';

import axios from '@/portainer/services/axios/axios';

import { Button } from '@@/buttons';

import { PanelProps, nameOf } from './access';
import styles from './AccessCenter.module.css';

interface Event {
  At: number;
  ActorID: number;
  Action: string;
  Reason: string;
  Before: string;
  After: string;
  EndpointID: number;
  Revision: number;
}

export function AccessHistory({
  data,
  domains,
  review,
  filtered,
}: PanelProps & { filtered: boolean }) {
  const [search, setSearch] = useState('');
  const query = useQuery({
    queryKey: ['access-history', data.Revision],
    queryFn: async () =>
      (await axios.get<Event[] | null>('/roles/history')).data || [],
  });
  const events = (query.data || []).filter((e) => {
    const host = domains.some((d) => d.Endpoints.includes(e.EndpointID));
    return (
      (!filtered || !e.EndpointID || host) &&
      [
        nameOf(data.Users, e.ActorID),
        e.Action,
        e.Reason,
        e.Before,
        e.After,
        String(e.Revision),
      ]
        .join(' ')
        .toLowerCase()
        .includes(search.trim().toLowerCase())
    );
  });
  return (
    <section className={styles.panel}>
      <div className={styles.bar}>
        <div>
          <h3>History</h3>
          <small>
            Recent access changes, including shared membership updates. Rollback
            restores the host’s legacy access after review.
          </small>
        </div>
        <div className={styles.row}>
          <input
            type="search"
            className="form-control"
            aria-label="Filter history"
            placeholder="Actor, action, reason…"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
          <Button
            color="default"
            data-cy="access-export-history"
            disabled={!events.length}
            onClick={() =>
              saveAs(
                new Blob([JSON.stringify(events, null, 2)], {
                  type: 'application/json',
                }),
                'access-history.json'
              )
            }
          >
            Export JSON
          </Button>
        </div>
      </div>
      {query.isLoading && <p>Loading changes…</p>}
      {query.isError && <p role="alert">Unable to load access history.</p>}
      {query.isSuccess && !events.length && <p>No matching changes</p>}
      {!!events.length && (
        <div className={styles.scroll}>
          <table aria-label="Access history">
            <thead>
              <tr>
                <th>Revision · Time</th>
                <th>Actor</th>
                <th>Action</th>
                <th>Change</th>
                <th>Reason</th>
              </tr>
            </thead>
            <tbody>
              {events.map((e) => {
                const domain = domains.find((d) =>
                  d.Endpoints.includes(e.EndpointID)
                );
                return (
                  <tr key={e.Revision}>
                    <th scope="row">
                      #{e.Revision}
                      <small>{new Date(e.At * 1000).toLocaleString()}</small>
                    </th>
                    <td>
                      {e.ActorID ? nameOf(data.Users, e.ActorID) : 'System'}
                    </td>
                    <td>
                      {e.Action}
                      <small>
                        {e.EndpointID
                          ? nameOf(data.Environments, e.EndpointID)
                          : 'Shared'}
                      </small>
                    </td>
                    <td>
                      {e.Before} → {e.After}
                      {e.Action === 'enforce' &&
                        domain?.Mode === 'enforced' &&
                        !query.data?.some(
                          (later) =>
                            later.Revision > e.Revision &&
                            later.EndpointID === e.EndpointID &&
                            later.Action === 'enforce'
                        ) && (
                          <Button
                            color="link"
                            data-cy={'access-restore-' + e.Revision}
                            onClick={() =>
                              review(
                                { Action: 'rollback', EndpointID: domain.ID },
                                'Restore legacy access on ' +
                                  nameOf(data.Environments, domain.ID)
                              )
                            }
                          >
                            Preview rollback
                          </Button>
                        )}
                    </td>
                    <td>{e.Reason || '—'}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
