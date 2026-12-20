import { boolean, mixed, number, string } from 'yup';

import { repository } from '../../credentials/providers';

export function tlsSkipVerifyField(modeField: string) {
  return boolean().when(modeField, {
    is: 'saved',
    then: boolean().oneOf(
      [false],
      'Saved credentials require TLS verification.'
    ),
  });
}

export function repositoryUrlField(modeField: string) {
  return string()
    .required('Repository URL is required')
    .when(modeField, {
      is: 'saved',
      then: string().test(
        'verified-https',
        'Saved credentials require a valid HTTPS repository URL without a username, query or fragment.',
        (url) => !!url && !!repository(url)
      ),
    });
}

export type AuthenticationMode = 'none' | 'saved' | 'manual';

export type AuthenticationValues = {
  mode: AuthenticationMode;
  credentialId?: number;
  username?: string;
  password?: string;
};

export function authenticationFields(keepExistingPassword = false) {
  return {
    mode: mixed<AuthenticationMode>()
      .oneOf(['none', 'saved', 'manual'])
      .required(),
    credentialId: number().when('mode', {
      is: 'saved',
      then: number().integer().positive().required('Select a Git credential'),
    }),
    username: string().when('mode', {
      is: 'manual',
      then: string().trim().required('Username is required'),
    }),
    password: string().when('mode', {
      is: 'manual',
      then: keepExistingPassword
        ? string().optional()
        : string().trim().required('Personal access token is required'),
    }),
  };
}
