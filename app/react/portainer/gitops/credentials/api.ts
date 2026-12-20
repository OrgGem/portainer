import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import axios from '@/portainer/services/axios/axios';
import { withError, withInvalidate } from '@/react-tools/react-query';
import { useCurrentUser } from '@/react/hooks/useUser';

import { workflowQueryKeys } from '../queries/query-keys';
import { sourceQueryKeys } from '../sources/queries/query-keys';

interface Settings {
  name: string;
  provider: string;
  serverUrl: string;
  username: string;
  scopes: string[];
  expiresAt: string;
  userAccesses: number[];
  teamAccesses: number[];
}

interface Resource {
  id: number;
  name: string;
}

interface Repository extends Resource {
  url: string;
}

export interface Candidate extends Repository {
  username: string;
  credentialId: number;
  hasInline: boolean;
  tlsSkipVerify?: boolean;
}

export interface GitCredential extends Settings {
  id: number;
  version: number;
  status: 'unknown' | 'healthy' | 'error' | 'expired' | 'expiring';
  canManage: boolean;
  sources: Repository[];
  workflows: Resource[];
  history: { action: string; userId: number; timestamp: number }[];
}

// The write-only token is never part of a credential query key or response.
export interface CredentialPayload extends Settings {
  token?: string;
  sourceId?: number;
  version?: number;
}

export interface TestResult {
  success: boolean;
  results: {
    sourceId: number;
    url: string;
    success: boolean;
    error?: string;
  }[];
}

const base = '/gitops/credentials';
export const credentialQueryKeys = ['gitops', 'credentials'] as const;

export function useGitCredentials(enabled = true) {
  const { user } = useCurrentUser();
  return useQuery({
    queryKey: [...credentialQueryKeys, user.Id],
    queryFn: async () => {
      const { data } = await axios.get<GitCredential[]>(base);
      return (data ?? []).map((item) => ({
        ...item,
        scopes: item.scopes ?? [],
        sources: item.sources ?? [],
        workflows: item.workflows ?? [],
        history: item.history ?? [],
        userAccesses: item.userAccesses ?? [],
        teamAccesses: item.teamAccesses ?? [],
      }));
    },
    enabled,
    ...withError('Failed to load Git credentials'),
  });
}

export function useCandidates(enabled = true) {
  const { user, isPureAdmin } = useCurrentUser();
  return useQuery({
    queryKey: [...credentialQueryKeys, 'candidates', user.Id],
    queryFn: async () => {
      const { data } = await axios.get<Candidate[]>(`${base}/candidates`);
      return data ?? [];
    },
    enabled: isPureAdmin && enabled,
    ...withError('Failed to load Git sources'),
  });
}

export function useSaveCredential(
  id: number | undefined,
  payload: CredentialPayload
) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      if (id) {
        await axios.put(`${base}/${id}`, payload);
      } else {
        await axios.post(base, payload);
      }
    },
    cacheTime: 0,
    ...withError('Unable to save Git credential'),
    ...withInvalidate(
      client,
      [credentialQueryKeys, sourceQueryKeys.all, workflowQueryKeys.all],
      { skipRefresh: true }
    ),
  });
}

export function useDeleteCredential(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => axios.delete(`${base}/${id}`),
    ...withError('Unable to delete Git credential'),
    ...withInvalidate(client, [credentialQueryKeys], { skipRefresh: true }),
  });
}

export function useTestCredential(
  id: number | undefined,
  payload: CredentialPayload
) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (repoUrl: string) => {
      const { data } = await axios.post<TestResult>(`${base}/test`, {
        ...payload,
        id,
        repoUrl,
      });
      return data;
    },
    cacheTime: 0,
    ...withError('Unable to test Git credential'),
    ...withInvalidate(client, [credentialQueryKeys], { skipRefresh: true }),
  });
}

export function useAssignCredential({ id, version }: GitCredential) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (body: { sourceIds: number[]; dryRun: boolean }) => {
      const { data } = await axios.post<TestResult>(`${base}/${id}/assign`, {
        ...body,
        version,
      });
      return data;
    },
    ...withError('Unable to assign Git credential'),
    onSuccess: (data, { dryRun }) => {
      if (!dryRun && data.success) {
        return withInvalidate(
          client,
          [credentialQueryKeys, sourceQueryKeys.all, workflowQueryKeys.all],
          { skipRefresh: true }
        ).onSuccess();
      }
      return undefined;
    },
  });
}
