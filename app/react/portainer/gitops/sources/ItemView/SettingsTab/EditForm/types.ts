import { boolean as yupBoolean, object, string } from 'yup';

import {
  AuthenticationValues,
  authenticationFields,
  repositoryUrlField,
  tlsSkipVerifyField,
} from '../../../components/authentication';
import { intervalValidation } from '../../../components/IntervalField';

export interface SettingsFormValues extends AuthenticationValues {
  name: string;
  url: string;
  tlsSkipVerify: boolean;
  pollingEnabled: boolean;
  interval: string;
}

export function validationSchema(keepExistingPassword = false) {
  return object({
    name: string().required('Name is required'),
    url: repositoryUrlField('mode'),
    tlsSkipVerify: tlsSkipVerifyField('mode').defined(),
    ...authenticationFields(keepExistingPassword),
    pollingEnabled: yupBoolean().defined(),
    interval: string()
      .default('')
      .when('pollingEnabled', {
        is: true,
        then: () => intervalValidation(),
      }),
  });
}
