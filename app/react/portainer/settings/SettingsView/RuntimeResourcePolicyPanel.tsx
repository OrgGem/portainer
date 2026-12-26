import { Field, Form, Formik, useFormikContext } from 'formik';
import { Gauge } from 'lucide-react';

import type { PortainerRuntimeResourcePolicy } from '@api/types.gen';

import { notifySuccess } from '@/portainer/services/notifications';

import { Alert } from '@@/Alert';
import { Widget } from '@@/Widget';
import { LoadingButton } from '@@/buttons';
import { FormControl } from '@@/form-components/FormControl';
import { Input } from '@@/form-components/Input';
import { SwitchField } from '@@/form-components/SwitchField';

import { useUpdateSettingsMutation } from '../queries';

import {
  capacityAtFullLimits,
  defaultPolicy,
  policyValidation,
  PolicyValues,
} from './runtimeResourcePolicy';

export function RuntimeResourcePolicyPanel({
  policy,
}: {
  policy?: PortainerRuntimeResourcePolicy;
}) {
  const mutation = useUpdateSettingsMutation();
  return (
    <Widget id="runtime-resource-policy">
      <Widget.Title icon={Gauge} title="Container resource limits" />
      <Widget.Body>
        <Formik<PolicyValues>
          initialValues={{ ...defaultPolicy, ...policy }}
          enableReinitialize
          validationSchema={policyValidation}
          validateOnMount
          onSubmit={(values) =>
            mutation.mutate(
              { RuntimeResourcePolicy: values },
              {
                onSuccess: () =>
                  notifySuccess('Success', 'Container resource limits saved'),
              }
            )
          }
        >
          {({ values, initialValues, isValid, dirty, setValues }) => (
            <Form noValidate className="max-w-4xl space-y-4">
              <SwitchField
                name="Enabled"
                label="Automatically limit containers"
                data-cy="runtime-policy-enabled"
                checked={values.Enabled}
                disabled={mutation.isLoading}
                onChange={(enabled) =>
                  setValues({
                    ...(isValid ? values : initialValues),
                    Enabled: enabled,
                  })
                }
              />
              <p>
                Apply these defaults to new and recreated containers in all
                Docker Standalone environments, including Compose services on
                Local and Agent hosts.
              </p>
              {!values.Enabled && (
                <Alert color="info" title="Global enforcement is off">
                  Hosts using Static or Hybrid still use the limits below. You
                  can edit and save these limits without enabling them for other
                  hosts. Changes affect all hosts using Static or Hybrid.
                </Alert>
              )}
              <fieldset disabled={mutation.isLoading} className="space-y-4">
                <ResourceLimits />
                <DiskLimits />
                {isValid && <CapacityEstimate values={values} />}
              </fieldset>
              <LoadingButton
                type="submit"
                isLoading={mutation.isLoading}
                disabled={!isValid || !dirty}
                loadingText="Saving"
                data-cy="save-runtime-resource-policy"
              >
                Save container limits
              </LoadingButton>
            </Form>
          )}
        </Formik>
      </Widget.Body>
    </Widget>
  );
}

function ResourceLimits() {
  return (
    <div>
      <h3 className="text-base font-medium">CPU and memory</h3>
      <p>
        Enter percentages of total host capacity (1–100%). Portainer preserves
        stricter limits and applies these caps when limits are missing or
        higher. Environments using the same Docker daemon share a budget.
      </p>
      <div className="grid gap-x-5 sm:grid-cols-2">
        <LimitField name="CPUPercent" label="CPU per container (%)" />
        <LimitField name="HostCPUPercent" label="Host CPU budget (%)" />
        <LimitField name="MemoryPercent" label="Memory per container (%)" />
        <LimitField name="HostMemoryPercent" label="Host memory budget (%)" />
      </div>
      <p className="text-muted">
        Docker disables swap where supported. A memory reservation above the
        limit prevents creation. Exceeding the limit at runtime can stop the
        container.
      </p>
    </div>
  );
}

function DiskLimits() {
  return (
    <div>
      <h3 className="text-base font-medium">Disk and logs</h3>
      <p>
        Use 0 to leave a limit off. Writable layer quotas start at 64 MiB and
        exclude volumes, bind mounts and logs. Check your Docker storage driver
        before enabling quotas. Unsupported hosts will reject new containers.
      </p>
      <div className="grid gap-x-5 sm:grid-cols-2">
        <LimitField
          name="DiskLimitMiB"
          label="Writable layer per container (MiB)"
          min={0}
          max={1048576}
        />
        <LimitField
          name="HostDiskMiB"
          label="Host disk budget (MiB)"
          min={0}
          max={16777216}
        />
        <LimitField
          name="LogSizeMiB"
          label="Size per log file (MiB)"
          min={0}
          max={1024}
        />
        <p className="text-muted self-center">
          With a size limit, Docker keeps up to three files per container for
          the <code>json-file</code> and <code>local</code> drivers.
        </p>
      </div>
    </div>
  );
}

function LimitField({
  name,
  label,
  min = 1,
  max = 100,
}: {
  name: Exclude<keyof PolicyValues, 'Enabled'>;
  label: string;
  min?: number;
  max?: number;
}) {
  const { errors } = useFormikContext<PolicyValues>();
  const id = `runtime-${name}`;
  return (
    <FormControl
      label={label}
      inputId={id}
      size="vertical"
      errors={errors[name]}
    >
      <Field
        as={Input}
        id={id}
        data-cy={id}
        name={name}
        type="number"
        min={min}
        max={max}
        step={1}
        aria-invalid={!!errors[name]}
      />
    </FormControl>
  );
}

function CapacityEstimate({ values }: { values: PolicyValues }) {
  const count = capacityAtFullLimits(values);
  if (!Number.isFinite(count) || count < 1) {
    return null;
  }
  return (
    <Alert
      color="info"
      title={`Estimated capacity at full limits is ${count} ${count === 1 ? 'container' : 'containers'} per host.`}
    >
      Portainer rejects new requests that exceed the budget. Stopped containers
      keep their reservation until removed. Host reserves, adopted workloads and
      active builds can further reduce this estimate.
    </Alert>
  );
}
