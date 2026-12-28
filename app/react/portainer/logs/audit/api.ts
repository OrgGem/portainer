import { useQuery } from '@tanstack/react-query';
import { isAxiosError } from 'axios';

import axios from '@/portainer/services/axios/axios';
import { useCurrentUser } from '@/react/hooks/useUser';

const base = '/useractivity/audit';

export function useAuditQuery<T>(
  path: string,
  {
    params,
    enabled = true,
    live = false,
  }: {
    params?: object;
    enabled?: boolean;
    live?: boolean | ((data?: T) => boolean);
  } = {}
) {
  const { user } = useCurrentUser();
  return useQuery({
    queryKey: ['audit', user.Id, path, params],
    queryFn: async ({ signal }) => {
      const { data } = await axios.get<T>(`${base}/${path}`, {
        params,
        signal,
      });
      return data;
    },
    enabled,
    cacheTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchIntervalInBackground: false,
    refetchInterval: (data, query) =>
      query.state.fetchStatus === 'idle' &&
      (typeof live === 'function' ? live(data) : live)
        ? 30000
        : false,
  });
}

export async function submit<T>(path: string, body: object) {
  const { data } = await axios.request<T>({
    method: path === 'settings' ? 'put' : 'post',
    url: `${base}/${path}`,
    data: body,
  });
  return data;
}

export function auditError(error: unknown) {
  if (isAxiosError(error)) {
    switch (error.response?.status ?? 0) {
      case 401:
      case 403:
        return 'Only Portainer administrators can access audit logs.';
      case 404:
        return 'The requested record is no longer available.';
      case 409:
        return 'The data changed or the preview expired. Refresh and try again.';
      case 429:
        return 'The audit service is busy. Wait before trying again.';
      case 503:
        return 'Audit storage is unavailable. Check the free disk space and permissions.';
    }
    const message = error.response?.data?.message;
    if (typeof message === 'string' && message) return message.slice(0, 256);
  }
  return 'Could not complete this operation. Check your connection and try again.';
}
