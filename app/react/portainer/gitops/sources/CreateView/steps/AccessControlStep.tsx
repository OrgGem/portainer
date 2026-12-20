import { useEffect } from 'react';
import { useFormikContext } from 'formik';

import { useIsPureAdmin } from '@/react/hooks/useUser';
import { EditDetails } from '@/react/portainer/access-control/EditDetails';
import { ResourceControlOwnership } from '@/react/portainer/access-control/types';

import { Widget } from '@@/Widget';

import { validationSchema } from '../validation';
import { FormValues } from '../type';

export function AccessControlStep() {
  const { values, errors, setValues } = useFormikContext<FormValues>();
  const isPureAdmin = useIsPureAdmin();
  const isPublicVisible =
    isPureAdmin || values.git.authentication.mode !== 'saved';

  useEffect(() => {
    if (
      !isPublicVisible &&
      values.ownership === ResourceControlOwnership.PUBLIC
    ) {
      setValues((current) => ({
        ...current,
        ownership: ResourceControlOwnership.PRIVATE,
      }));
    }
  }, [isPublicVisible, setValues, values.ownership]);

  return (
    <>
      <Widget.Title
        title="Access control"
        subtitle="Configure who can use this source to create workflows and deployments."
      />
      <Widget.Body>
        <EditDetails
          resourceName="source"
          values={values}
          onChange={({ ownership, authorizedTeams, authorizedUsers }) => {
            setValues((values) => ({
              ...values,
              ownership,
              authorizedTeams,
              authorizedUsers,
            }));
          }}
          errors={errors}
          isPublicVisible={isPublicVisible}
        />
      </Widget.Body>
    </>
  );
}

export function validateAccessControlStep() {
  return validationSchema().pick([
    'ownership',
    'authorizedUsers',
    'authorizedTeams',
  ]);
}
