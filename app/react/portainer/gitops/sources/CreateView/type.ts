import { type SourcesGitSourceCreatePayload } from '@api/types.gen';

import {
  AccessControlFormData,
  ResourceControlOwnership,
} from '@/react/portainer/access-control/types';

import { AuthenticationValues } from '../components/authentication';

import { CreateSourcePayload } from './useSourceCreateMutation';

type GitFormValues = {
  url: string;
  authentication: AuthenticationValues;
  tlsSkipVerify?: boolean;
  polling: {
    enabled: boolean;
    interval: string;
  };
  /** Mirrors the connection-test result; not sent in the create payload. */
  connectionOk: boolean;
};

export const FormValueTypes = ['git', 'registry', 'helm'] as const;

export type FormValues = AccessControlFormData & {
  name: string;
  type: (typeof FormValueTypes)[number];
  git: GitFormValues;
};

export function formValuesToCreatePayload({
  name,
  type,
  git: { authentication, tlsSkipVerify, url, polling },
  authorizedTeams,
  authorizedUsers,
  ownership,
}: FormValues): CreateSourcePayload {
  return {
    type,
    git: {
      name,
      tlsSkipVerify,
      url,
      ...buildAuthPayload(authentication),
      administratorsOnly: ownership === ResourceControlOwnership.ADMINISTRATORS,
      public: ownership === ResourceControlOwnership.PUBLIC,
      teamAccesses: authorizedTeams,
      userAccesses: authorizedUsers,
      interval: polling.enabled ? polling.interval : '',
    },
  };
}

export function gitFormValuesToTestPayload({
  authentication,
  url,
  tlsSkipVerify,
}: GitFormValues): SourcesGitSourceCreatePayload {
  return {
    url,
    tlsSkipVerify,
    ...buildAuthPayload(authentication),
  };
}

function buildAuthPayload({
  mode,
  credentialId,
  username,
  password,
}: AuthenticationValues): Pick<
  SourcesGitSourceCreatePayload,
  'authentication' | 'credentialId'
> {
  if (mode === 'saved') {
    return { credentialId };
  }
  if (mode === 'manual' && username && password) {
    return { authentication: { username, password } };
  }
  return {};
}
