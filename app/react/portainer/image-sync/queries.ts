import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import {
  imageSyncJobCancel,
  imageSyncJobCreate,
  imageSyncJobList,
  imageSyncPlan,
} from '@api/sdk.gen';
import { ImagesyncjobsJob, ImagesyncjobsRequest } from '@api/types.gen';

import { parseAxiosError } from '@/portainer/services/axios/axios';
import {
  mutationOptions,
  withError,
  withInvalidate,
} from '@/react-tools/react-query';

const jobsKey = ['image-sync', 'jobs'];

export function isActive(status?: string) {
  return status === 'queued' || status === 'running';
}

export function useImageSyncJobs() {
  return useQuery(
    jobsKey,
    async () => {
      try {
        return (await imageSyncJobList()).data;
      } catch (err) {
        throw parseAxiosError(err, 'Unable to retrieve the image sync jobs');
      }
    },
    {
      // Follow running transfers closely, and notice jobs of other admins.
      refetchInterval: (jobs?: ImagesyncjobsJob[]) =>
        jobs?.some((job) => isActive(job.Status)) ? 2000 : 15000,
      ...withError('Unable to retrieve the image sync jobs'),
    }
  );
}

export function useImageSyncPlan() {
  return useMutation(async (body: ImagesyncjobsRequest) => {
    try {
      return (await imageSyncPlan({ body })).data;
    } catch (err) {
      throw parseAxiosError(err, 'Unable to check the image sync');
    }
  }, withError('Unable to check the image sync'));
}

export function useCreateImageSyncJob() {
  const queryClient = useQueryClient();

  return useMutation(
    async (body: ImagesyncjobsRequest) => {
      try {
        return (await imageSyncJobCreate({ body })).data;
      } catch (err) {
        throw parseAxiosError(err, 'Unable to start the image sync');
      }
    },
    mutationOptions(
      withInvalidate(queryClient, [jobsKey]),
      withError('Unable to start the image sync')
    )
  );
}

export function useCancelImageSyncJob() {
  const queryClient = useQueryClient();

  return useMutation(
    async (id: string) => {
      try {
        await imageSyncJobCancel({ path: { id } });
      } catch (err) {
        throw parseAxiosError(err, 'Unable to cancel the job');
      }
    },
    mutationOptions(
      withInvalidate(queryClient, [jobsKey]),
      withError('Unable to cancel the job')
    )
  );
}
