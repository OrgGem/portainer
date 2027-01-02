import { Field, Form, Formik } from 'formik';
import { Copy } from 'lucide-react';
import { number, object } from 'yup';

import { notifySuccess } from '@/portainer/services/notifications';

import { LoadingButton } from '@@/buttons';
import { FormControl } from '@@/form-components/FormControl';
import { Input } from '@@/form-components/Input';
import { Widget } from '@@/Widget';

import { useUpdateSettingsMutation } from '../queries';

const defaultBandwidth = 4;

const validationSchema = object({
  bandwidth: number()
    .typeError('Bandwidth is required')
    .integer('Use whole MB/s')
    .min(1)
    .max(10000)
    .required()
    .label('Bandwidth'),
});

export function ImageSyncPanel({ bandwidth }: { bandwidth?: number }) {
  const mutation = useUpdateSettingsMutation();

  return (
    <Widget id="image-sync">
      <Widget.Title icon={Copy} title="Image sync" />
      <Widget.Body>
        <Formik
          initialValues={{ bandwidth: bandwidth || defaultBandwidth }}
          enableReinitialize
          validationSchema={validationSchema}
          validateOnMount
          onSubmit={(values) =>
            mutation.mutate(
              { ImageSyncBandwidthMBps: Number(values.bandwidth) },
              {
                onSuccess: () =>
                  notifySuccess('Success', 'Image sync settings saved'),
              }
            )
          }
        >
          {({ isValid, dirty, errors }) => (
            <Form noValidate className="max-w-4xl space-y-4">
              <p>
                Image sync copies one image at a time, so this is the limit for
                all of its traffic together. 1 MB/s is 1,000,000 bytes per
                second. A change applies from the next transfer on.
              </p>
              <FormControl
                label="Bandwidth limit (MB/s)"
                inputId="image-sync-bandwidth"
                size="vertical"
                errors={errors.bandwidth}
              >
                <Field
                  as={Input}
                  type="number"
                  name="bandwidth"
                  id="image-sync-bandwidth"
                  data-cy="image-sync-bandwidth"
                  min={1}
                  max={10000}
                  step={1}
                  aria-invalid={!!errors.bandwidth}
                />
              </FormControl>
              <LoadingButton
                type="submit"
                isLoading={mutation.isLoading}
                disabled={!isValid || !dirty}
                loadingText="Saving"
                data-cy="save-image-sync"
              >
                Save image sync settings
              </LoadingButton>
            </Form>
          )}
        </Formik>
      </Widget.Body>
    </Widget>
  );
}
