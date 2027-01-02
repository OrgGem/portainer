import { Form, Formik, useFormikContext } from 'formik';
import { useQueryClient } from '@tanstack/react-query';
import { Monitor } from 'lucide-react';
import { SchemaOf, object, string } from 'yup';

import { notifySuccess } from '@/portainer/services/notifications';
import {
  queryKey as systemStatusKey,
  useSystemStatus,
} from '@/react/portainer/system/useSystemStatus';

import { Button, LoadingButton } from '@@/buttons';
import { TextTip } from '@@/Tip/TextTip';
import { Widget } from '@@/Widget';
import { FormControl } from '@@/form-components/FormControl';
import { Input } from '@@/form-components/Input';

import { useSettings, useUpdateSettingsMutation } from '../queries';

// The version the Server's startup script for this image was tested with.
export const testedBrowserImage =
  'jlesage/firefox-esr@sha256:32c4fd822e87a9289f89f5b69447cf970c8f3a7d1a86b8c0e9b317aea6148fde';

interface FormValues {
  image: string;
}

export function RemoteBrowserPanel() {
  const settingsQuery = useSettings(
    (settings) => settings.RemoteBrowserImage || ''
  );
  const statusQuery = useSystemStatus();
  const mutation = useUpdateSettingsMutation();
  const queryClient = useQueryClient();

  if (settingsQuery.data === undefined) {
    return null;
  }
  const saved = settingsQuery.data;

  return (
    <Widget id="remote-browser">
      <Widget.Title icon={Monitor} title="Remote browser" />
      <Widget.Body>
        <div className="mb-3">
          <TextTip color="blue">
            The image that the Browser page of a container runs. Use
            jlesage/firefox-esr, or the browser-agent image built from this
            repository. Portainer does not pull it: pull the same image on every
            Docker host first.
          </TextTip>
        </div>

        {!saved && statusQuery.data?.RemoteBrowserEnabled && (
          <div className="mb-3">
            <TextTip color="orange">
              Remote browser is using PORTAINER_BROWSER_IMAGE from the Portainer
              Server. An image saved here replaces it.
            </TextTip>
          </div>
        )}

        <Formik<FormValues>
          initialValues={{ image: saved }}
          validationSchema={validation}
          onSubmit={handleSubmit}
          enableReinitialize
          validateOnMount
        >
          <InnerForm isLoading={mutation.isLoading} />
        </Formik>
      </Widget.Body>
    </Widget>
  );

  function handleSubmit({ image }: FormValues) {
    mutation.mutate(
      { RemoteBrowserImage: image.trim() },
      {
        onSuccess() {
          queryClient.invalidateQueries(systemStatusKey);
          notifySuccess('Success', 'Remote browser settings updated');
        },
      }
    );
  }
}

function InnerForm({ isLoading }: { isLoading: boolean }) {
  const { values, errors, isValid, dirty, setFieldValue, handleChange } =
    useFormikContext<FormValues>();

  return (
    <Form className="form-horizontal">
      <FormControl
        label="Browser image"
        inputId="remote-browser-image"
        errors={errors.image}
      >
        <Input
          id="remote-browser-image"
          name="image"
          data-cy="remote-browser-image"
          value={values.image}
          onChange={handleChange}
          placeholder="Leave empty to disable"
        />
        <Button
          color="link"
          data-cy="remote-browser-use-tested"
          onClick={() => setFieldValue('image', testedBrowserImage)}
        >
          Use the tested jlesage/firefox-esr image
        </Button>
      </FormControl>

      <div className="form-group">
        <div className="col-sm-12">
          <LoadingButton
            type="submit"
            isLoading={isLoading}
            loadingText="Saving..."
            disabled={!isValid || !dirty}
            data-cy="remote-browser-save"
          >
            Save remote browser settings
          </LoadingButton>
        </div>
      </div>
    </Form>
  );
}

function validation(): SchemaOf<FormValues> {
  return object({
    image: string()
      .default('')
      .max(512, 'Use at most 512 characters.')
      .test(
        'no-spaces',
        'An image name cannot contain spaces.',
        (value) => !/\s/.test(value?.trim() ?? '')
      ),
  });
}
