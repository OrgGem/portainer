import { useQueryClient } from '@tanstack/react-query';
import { Monitor } from 'lucide-react';
import { useState } from 'react';
import { sortBy } from 'lodash';

import { notifySuccess } from '@/portainer/services/notifications';
import { supportsBrowserEnvironment } from '@/react/docker/containers/BrowserView/target';
import { useEnvironmentList } from '@/react/portainer/environments/queries';
import { EnvironmentType } from '@/react/portainer/environments/types';
import {
  queryKey as systemStatusKey,
  useSystemStatus,
} from '@/react/portainer/system/useSystemStatus';

import { Alert } from '@@/Alert';
import { LoadingButton } from '@@/buttons';
import { TextTip } from '@@/Tip/TextTip';
import { Widget } from '@@/Widget';
import { FormControl } from '@@/form-components/FormControl';
import { PortainerSelect } from '@@/form-components/PortainerSelect';

import { useSettings, useUpdateSettingsMutation } from '../queries';

import { imageReferences, useBrowserImages } from './useBrowserImages';

// The version the Server's startup script for this image was tested with.
export const testedBrowserImage =
  'jlesage/firefox-esr@sha256:32c4fd822e87a9289f89f5b69447cf970c8f3a7d1a86b8c0e9b317aea6148fde';

export function RemoteBrowserPanel() {
  const settingsQuery = useSettings(
    (settings) => settings.RemoteBrowserImage || ''
  );
  const statusQuery = useSystemStatus();
  const mutation = useUpdateSettingsMutation();
  const queryClient = useQueryClient();
  const [selectedImage, setSelectedImage] = useState<string>();
  const [selectedEnvironment, setSelectedEnvironment] = useState<number>();

  const environmentsQuery = useEnvironmentList({
    pageLimit: 0,
    types: [EnvironmentType.Docker, EnvironmentType.AgentOnDocker],
  });
  // The local socket comes first.
  const environments = sortBy(
    environmentsQuery.environments.filter(supportsBrowserEnvironment),
    (environment) => environment.Type !== EnvironmentType.Docker
  );
  const environmentId = selectedEnvironment || environments[0]?.Id;
  const imagesQuery = useBrowserImages(environmentId);

  if (settingsQuery.data === undefined) {
    return null;
  }
  const saved = settingsQuery.data;
  const image = selectedImage ?? saved;

  const references = imageReferences(imagesQuery.data || [], saved);
  const missing = !!saved && !references.includes(saved);
  const options = [
    { value: '', label: 'Not set' },
    ...references.map((value) => ({ value, label: value })),
    ...(missing ? [{ value: saved, label: saved }] : []),
  ];

  return (
    <Widget id="remote-browser">
      <Widget.Title icon={Monitor} title="Remote browser" />
      <Widget.Body>
        <div className="mb-3">
          <TextTip color="blue">
            The image that the Browser page of a container runs. Pull it on the
            Docker host first: only images that can run a browser session are
            listed. Other Docker hosts need the same image.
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

        <form
          className="form-horizontal"
          onSubmit={(event) => {
            event.preventDefault();
            save();
          }}
        >
          {environments.length > 1 && (
            <FormControl
              label="Images from environment"
              inputId="remote-browser-environment"
            >
              <PortainerSelect<number>
                inputId="remote-browser-environment"
                data-cy="remote-browser-environment"
                value={environmentId}
                onChange={(id) => setSelectedEnvironment(id ?? undefined)}
                options={environments.map(({ Id, Name }) => ({
                  value: Id,
                  label: Name,
                }))}
              />
            </FormControl>
          )}

          <FormControl label="Browser image" inputId="remote-browser-image">
            <PortainerSelect<string>
              inputId="remote-browser-image"
              data-cy="remote-browser-image"
              value={image}
              onChange={(value) => setSelectedImage(value ?? '')}
              options={options}
              isLoading={imagesQuery.isInitialLoading}
            />
          </FormControl>

          {!environmentsQuery.isLoading && environments.length === 0 && (
            <Alert color="info">
              No environment can run a browser session. It needs a standalone
              Linux Docker host, connected locally or through an Agent.
            </Alert>
          )}
          {imagesQuery.isError && (
            <Alert color="error">
              Unable to list the images of this environment.
            </Alert>
          )}
          {imagesQuery.isSuccess && imagesQuery.data.length === 0 && (
            <Alert color="info">
              No browser image on this environment. Pull one on its Images page,
              for example the tested{' '}
              <code className="break-all">{testedBrowserImage}</code>
            </Alert>
          )}
          {imagesQuery.isSuccess && missing && (
            <Alert color="warn">
              The saved image is not on this environment. Pull it there, or
              select another one.
            </Alert>
          )}

          <div className="form-group">
            <div className="col-sm-12">
              <LoadingButton
                type="submit"
                isLoading={mutation.isLoading}
                loadingText="Saving..."
                disabled={image === saved}
                data-cy="remote-browser-save"
              >
                Save remote browser settings
              </LoadingButton>
            </div>
          </div>
        </form>
      </Widget.Body>
    </Widget>
  );

  function save() {
    mutation.mutate(
      { RemoteBrowserImage: image },
      {
        onSuccess() {
          setSelectedImage(undefined);
          queryClient.invalidateQueries(systemStatusKey);
          notifySuccess('Success', 'Remote browser settings updated');
        },
      }
    );
  }
}
