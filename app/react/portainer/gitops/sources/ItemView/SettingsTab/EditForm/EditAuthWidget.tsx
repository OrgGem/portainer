import { LockIcon } from 'lucide-react';
import { useFormikContext } from 'formik';

import { Card } from '@@/primitives/Card';

import { GitAuthentication } from '../../../components/GitAuthentication';

import { SettingsFormValues } from './types';

export function EditAuthWidget() {
  const { values, initialValues, errors, setValues } =
    useFormikContext<SettingsFormValues>();

  return (
    <Card.Container>
      <Card.Header
        icon={LockIcon}
        title="Authentication"
        subtitle="Choose how Portainer authenticates to this source"
      />
      <Card.Body>
        <GitAuthentication
          values={values}
          url={values.url}
          keepExistingPassword={initialValues.mode === 'manual'}
          errors={errors}
          onChange={(changed) =>
            setValues((old) => ({
              ...old,
              ...changed,
              tlsSkipVerify:
                changed.mode === 'saved' ? false : old.tlsSkipVerify,
            }))
          }
        />
      </Card.Body>
    </Card.Container>
  );
}
