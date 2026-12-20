import { useFormikContext } from 'formik';

import { FormSection } from '@@/form-components/FormSection';

import { GitAuthentication } from '../../components/GitAuthentication';
import { FormValues } from '../type';

export function Authentication() {
  const { values, setValues, errors } = useFormikContext<FormValues>();

  if (values.type !== 'git') {
    return null;
  }

  const { authentication } = values.git;

  return (
    <FormSection title="Authentication">
      <GitAuthentication
        values={authentication}
        url={values.git.url}
        errors={errors.git?.authentication}
        onChange={(changed) =>
          setValues((old) => ({
            ...old,
            git: {
              ...old.git,
              tlsSkipVerify:
                changed.mode === 'saved' ? false : old.git.tlsSkipVerify,
              authentication: { ...old.git.authentication, ...changed },
            },
          }))
        }
      />
    </FormSection>
  );
}
