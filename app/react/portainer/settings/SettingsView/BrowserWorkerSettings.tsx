import { Field, Form, Formik, FormikErrors } from 'formik';
import { isEqual } from 'lodash';

import type { PortainerBrowserWorkerSettings as Worker } from '@api/types.gen';

import { notifySuccess } from '@/portainer/services/notifications';

import { Alert } from '@@/Alert';
import { Button, LoadingButton } from '@@/buttons';
import { FormControl } from '@@/form-components/FormControl';
import { Input } from '@@/form-components/Input';

import { useUpdateSettingsMutation } from '../queries';

const defaults: Worker = {
  CPUMilli: 500,
  MemoryMiB: 768,
  PidsLimit: 512,
  SessionTimeoutMinutes: 10,
  Resolution: '1280x720',
  FrameRate: 15,
};

const limits = [
  { name: 'CPUMilli', label: 'CPU limit (millicores)', min: 100, max: 4000 },
  { name: 'MemoryMiB', label: 'Memory limit (MiB)', min: 512, max: 4096 },
  { name: 'PidsLimit', label: 'Process limit (PIDs)', min: 128, max: 2048 },
  {
    name: 'SessionTimeoutMinutes',
    label: 'Session timeout (minutes)',
    min: 1,
    max: 60,
  },
  { name: 'FrameRate', label: 'Frame rate (FPS)', min: 1, max: 30 },
] as const;

const resolutions: Worker['Resolution'][] = [
  '1280x720',
  '1366x768',
  '1600x900',
  '1920x1080',
];

function validate(values: Worker) {
  const errors: FormikErrors<Worker> = {};
  limits.forEach(({ name, min, max }) => {
    const value = values[name];
    if (!Number.isInteger(value) || value < min || value > max) {
      errors[name] = `Enter a whole number from ${min} to ${max}.`;
    }
  });
  if (!resolutions.includes(values.Resolution)) {
    errors.Resolution = 'Choose a supported resolution.';
  }
  return errors;
}

export function BrowserWorkerSettings({ settings }: { settings?: Worker }) {
  const mutation = useUpdateSettingsMutation();
  const initialValues = settings ?? defaults;
  return (
    <Formik<Worker>
      initialValues={initialValues}
      enableReinitialize
      validate={validate}
      validateOnMount
      onSubmit={(values) => {
        if (mutation.isLoading || isEqual(values, initialValues)) return;
        mutation.mutate(
          { RemoteBrowserWorker: values },
          {
            onSuccess: () =>
              notifySuccess('Success', 'Browser worker settings saved'),
          }
        );
      }}
    >
      {({ values, errors, isValid, dirty, setValues }) => (
        <Form noValidate className="max-w-4xl space-y-4">
          <p>
            Changes apply to new sessions on all Docker Local and Agent hosts.
            Host resource policies can lower the CPU and memory limits.
          </p>
          <fieldset
            disabled={mutation.isLoading}
            className="grid gap-x-5 sm:grid-cols-2 lg:grid-cols-3"
          >
            {limits.map(({ name, label, min, max }) => {
              const id = `browser-worker-${name}`;
              return (
                <FormControl
                  key={name}
                  label={label}
                  inputId={id}
                  size="vertical"
                  errors={errors[name]}
                >
                  <Field
                    as={Input}
                    name={name}
                    id={id}
                    data-cy={id}
                    type="number"
                    min={min}
                    max={max}
                    step={1}
                    aria-invalid={!!errors[name]}
                    aria-describedby={`${id}-range`}
                  />
                  <span id={`${id}-range`} className="text-muted mt-1 text-xs">
                    {min}–{max}
                    {name === 'CPUMilli' && ' · 1000 millicores = 1 CPU'}
                  </span>
                </FormControl>
              );
            })}
            <FormControl
              label="Resolution"
              inputId="browser-worker-resolution"
              size="vertical"
              errors={errors.Resolution}
            >
              <Field
                as="select"
                id="browser-worker-resolution"
                data-cy="browser-worker-resolution"
                className="form-control"
                name="Resolution"
              >
                {resolutions.map((resolution) => (
                  <option key={resolution} value={resolution}>
                    {resolution.replace('x', ' × ')}
                  </option>
                ))}
              </Field>
            </FormControl>
          </fieldset>
          <p className="text-muted">
            To start a worker, the host needs the configured memory plus a
            reserve of 512 MiB or 10% of host RAM, whichever is greater. Higher
            resolutions and frame rates can increase CPU and memory use.
          </p>
          <p className="text-muted">
            Only one worker can run per Docker host. It runs as a non-root user
            in a separate container and shares the target container&apos;s
            network.
          </p>
          {mutation.isError && (
            <Alert color="error">
              Unable to save browser worker settings. Check the values and try
              again.
            </Alert>
          )}
          <div className="flex flex-wrap gap-2">
            <LoadingButton
              type="submit"
              isLoading={mutation.isLoading}
              disabled={!isValid || !dirty || mutation.isLoading}
              loadingText="Saving..."
              data-cy="browser-worker-save"
            >
              Save worker settings
            </LoadingButton>
            <Button
              color="default"
              disabled={mutation.isLoading || isEqual(values, defaults)}
              onClick={() => setValues(defaults)}
              data-cy="browser-worker-defaults"
            >
              Restore defaults
            </Button>
          </div>
        </Form>
      )}
    </Formik>
  );
}
