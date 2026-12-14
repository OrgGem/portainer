import { useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';

import axios, { parseAxiosError } from '@/portainer/services/axios/axios';

import styles from './Traffic.module.css';

type Form = {
  Services: string[];
  Pending?: {
    ID: string;
    Route: { Host: string; Path: string; Service: string; Port: number };
  }[];
};

export function StackProposal({ stackId }: { stackId: number }) {
  const url = 'stacks/' + stackId + '/traffic-proposals';
  const [service, choose] = useState('');
  const [host, setHost] = useState('');
  const [path, setPath] = useState('/');
  const [port, setPort] = useState(8080);
  const form = useQuery({
    queryKey: ['traffic-proposals', stackId],
    queryFn: async () => (await axios.get<Form>(url)).data,
    refetchOnWindowFocus: false,
    retry: false,
    cacheTime: 0,
  });
  const submit = useMutation({
    mutationFn: async () =>
      axios.post(url, { Service: service, Host: host, Path: path, Port: port }),
    onSuccess: () => form.refetch(),
  });
  if (form.isError)
    return (
      <p>
        Traffic proposals require an installed gateway and permission to edit
        and deploy this stack.
      </p>
    );
  if (!form.data) return <p>Loading services…</p>;
  return (
    <div className={styles.page}>
      <section>
        <h4>Request a route</h4>
        <p>
          A gateway administrator reviews the hostname and service before
          publication. This request does not deploy the stack.
        </p>
        {form.data.Pending?.length ? (
          form.data.Pending.map((p) => (
            <p key={p.ID} role="status">
              Awaiting review · {p.Route.Host}
              {p.Route.Path} · port {p.Route.Port}
            </p>
          ))
        ) : (
          <>
            <div className={styles.grid}>
              <label>
                Service
                <select
                  value={service}
                  onChange={(e) => choose(e.target.value)}
                >
                  <option value="">Choose a service</option>
                  {form.data.Services.map((s) => (
                    <option key={s}>{s}</option>
                  ))}
                </select>
              </label>
              <label>
                Hostname
                <input value={host} onChange={(e) => setHost(e.target.value)} />
              </label>
              <label>
                Path prefix
                <input value={path} onChange={(e) => setPath(e.target.value)} />
              </label>
              <label>
                Target port
                <input
                  type="number"
                  value={port}
                  onChange={(e) => setPort(Number(e.target.value))}
                />
              </label>
            </div>
            <button
              type="button"
              disabled={submit.isLoading || !service || !host || !path || !port}
              onClick={() => submit.mutate()}
            >
              Submit for review
            </button>
            {submit.isError && (
              <p role="alert">
                {parseAxiosError(submit.error as Error).message}
              </p>
            )}
          </>
        )}
      </section>
    </div>
  );
}
