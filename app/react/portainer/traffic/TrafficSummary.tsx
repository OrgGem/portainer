import { useQuery } from '@tanstack/react-query';

import axios from '@/portainer/services/axios/axios';

import { Link } from '@@/Link';

import styles from './Traffic.module.css';

type Summary = {
  Installed: boolean;
  Status: string;
  Routes: number;
  Degraded: number;
  Sessions: number;
  Errors: number;
};

export function TrafficSummary({ id }: { id: number }) {
  const query = useQuery({
    queryKey: ['traffic-summary', id],
    queryFn: async () =>
      (await axios.get<Summary>('endpoints/' + id + '/traffic/summary')).data,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    staleTime: 60000,
    refetchInterval: 60000,
    refetchIntervalInBackground: false,
    retry: false,
  });
  const data = query.data;
  if (!data?.Installed) return null;
  return (
    <div className={styles.summary}>
      <strong>HAProxy · {query.isError ? 'Unknown' : data.Status}</strong>
      <span>{data.Routes} active routes</span>
      {!query.isError && data.Status === 'Synced' && (
        <>
          <span>{data.Degraded} degraded</span>
          <span>{data.Sessions} active sessions</span>
          <span>{data.Errors} HTTP 5xx</span>
        </>
      )}
      <Link
        to="portainer.traffic"
        params={{ environmentId: id }}
        data-cy="dashboard-traffic"
      >
        View traffic →
      </Link>
    </div>
  );
}
