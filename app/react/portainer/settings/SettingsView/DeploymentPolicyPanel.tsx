import { Field, Form, Formik } from 'formik';
import { Timer } from 'lucide-react';
import { boolean, number, object, SchemaOf } from 'yup';

import { notifySuccess } from '@/portainer/services/notifications';

import { Widget } from '@@/Widget';
import { LoadingButton } from '@@/buttons';
import { FormControl } from '@@/form-components/FormControl';
import { Input } from '@@/form-components/Input';
import { SwitchField } from '@@/form-components/SwitchField';

import { useUpdateSettingsMutation } from '../queries';
import { DeploymentPolicy } from '../types';

const defaults: DeploymentPolicy = {
  Enabled: false,
  MaxConcurrentDeployments: 1,
  CooldownSeconds: 30,
};

const validationSchema: SchemaOf<DeploymentPolicy> = object({
  Enabled: boolean().required(),
  MaxConcurrentDeployments: number()
    .integer()
    .min(1)
    .max(8)
    .required()
    .label('Concurrent deployments'),
  CooldownSeconds: number()
    .integer()
    .min(0)
    .max(3600)
    .required()
    .label('Cooldown'),
});

export function DeploymentPolicyPanel({
  policy,
}: {
  policy?: DeploymentPolicy;
}) {
  const mutation = useUpdateSettingsMutation();

  return (
    <Widget id="deployment-policy">
      <Widget.Title icon={Timer} title="Compose deployment policy" />
      <Widget.Body>
        <Formik<DeploymentPolicy>
          initialValues={{ ...defaults, ...policy }}
          enableReinitialize
          validationSchema={validationSchema}
          validateOnMount
          onSubmit={(values) =>
            mutation.mutate(
              { DeploymentPolicy: values },
              {
                onSuccess: () =>
                  notifySuccess('Success', 'Deployment policy saved'),
              }
            )
          }
        >
          {({ values, isValid, dirty, errors, setFieldValue }) => (
            <Form noValidate className="max-w-4xl space-y-4">
              <SwitchField
                name="deployment-policy-enabled"
                label="Limit concurrent deployments"
                data-cy="deployment-policy-enabled"
                checked={values.Enabled}
                disabled={mutation.isLoading}
                onChange={(enabled) => setFieldValue('Enabled', enabled)}
              />
              <p>
                When enabled, this policy limits new managed Compose deployments
                per Docker host through this Portainer server. It applies to
                Local and Agent environments. Configure build concurrency
                separately below.
              </p>
              <fieldset
                disabled={mutation.isLoading}
                className="grid gap-x-5 sm:grid-cols-2"
              >
                <FormControl
                  label="Concurrent deployments (1–8)"
                  inputId="deployment-concurrency"
                  size="vertical"
                  errors={errors.MaxConcurrentDeployments}
                >
                  <Field
                    as={Input}
                    type="number"
                    name="MaxConcurrentDeployments"
                    id="deployment-concurrency"
                    data-cy="deployment-concurrency"
                    min={1}
                    max={8}
                    step={1}
                    aria-invalid={!!errors.MaxConcurrentDeployments}
                  />
                </FormControl>
                <FormControl
                  label="Cooldown in seconds (0–3600)"
                  inputId="deployment-cooldown"
                  size="vertical"
                  errors={errors.CooldownSeconds}
                >
                  <Field
                    as={Input}
                    type="number"
                    name="CooldownSeconds"
                    id="deployment-cooldown"
                    data-cy="deployment-cooldown"
                    min={0}
                    max={3600}
                    step={1}
                    aria-invalid={!!errors.CooldownSeconds}
                  />
                </FormControl>
              </fieldset>
              <p className="text-muted">
                The cooldown starts when a deployment finishes, including
                failures. Set it to 0 to remove the global wait. Hosts can
                require a longer wait. If a host is busy, retry the deployment
                later.
              </p>
              <LoadingButton
                type="submit"
                isLoading={mutation.isLoading}
                disabled={!isValid || !dirty}
                loadingText="Saving"
                data-cy="save-deployment-policy"
              >
                Save deployment policy
              </LoadingButton>
            </Form>
          )}
        </Formik>
      </Widget.Body>
    </Widget>
  );
}
