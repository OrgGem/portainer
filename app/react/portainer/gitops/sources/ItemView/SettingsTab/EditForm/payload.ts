import { UpdateSourcePayload } from '../../../queries/useUpdateSourceMutation';

import { SettingsFormValues } from './types';

export function buildUpdatePayload(
  values: SettingsFormValues,
  initialValues: SettingsFormValues
): UpdateSourcePayload {
  return {
    name: changed(values.name, initialValues.name),
    url: changed(values.url, initialValues.url),
    tlsSkipVerify: changed(values.tlsSkipVerify, initialValues.tlsSkipVerify),
    ...buildAuthenticationPayload(values, initialValues),
    interval: changed(
      values.pollingEnabled ? values.interval : '',
      initialValues.interval
    ),
  };
}

function buildAuthenticationPayload(
  values: SettingsFormValues,
  initialValues: SettingsFormValues
): UpdateSourcePayload {
  if (values.mode === 'none') {
    return initialValues.mode === 'none' ? {} : { clearAuthentication: true };
  }

  if (values.mode === 'saved') {
    return initialValues.mode === 'saved' &&
      initialValues.credentialId === values.credentialId
      ? {}
      : { credentialId: values.credentialId };
  }

  const username =
    initialValues.mode === 'manual'
      ? changed(values.username, initialValues.username)
      : values.username;
  const password = values.password || undefined;
  return username || password ? { authentication: { username, password } } : {};
}

function changed<T>(value: T, initialValue: T) {
  return value === initialValue ? undefined : value;
}
