import { useQueryClient } from '@tanstack/react-query';
import { Monitor, RefreshCw } from 'lucide-react';
import { KeyboardEvent, ReactNode, useEffect, useState } from 'react';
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
import { Button, LoadingButton } from '@@/buttons';
import { TextTip } from '@@/Tip/TextTip';
import { Widget } from '@@/Widget';
import { Tabs } from '@@/primitives/Tabs/Tabs';
import { FormControl } from '@@/form-components/FormControl';
import { PortainerSelect } from '@@/form-components/PortainerSelect';

import { useSettings, useUpdateSettingsMutation } from '../queries';

import { BrowserImageAvailability } from './BrowserImageAvailability';
import { BrowserWorkerSettings } from './BrowserWorkerSettings';
import {
  imageReferences,
  useBrowserImages,
  useBrowserImageChecks,
} from './useBrowserImages';

// The version the Server's startup script for this image was tested with.
export const testedBrowserImage =
  'jlesage/firefox-esr@sha256:32c4fd822e87a9289f89f5b69447cf970c8f3a7d1a86b8c0e9b317aea6148fde';

export function RemoteBrowserPanel() {
  const settingsQuery = useSettings();
  const statusQuery = useSystemStatus();
  const mutation = useUpdateSettingsMutation();
  const queryClient = useQueryClient();
  // A check with no draft image follows the saved setting, including after Save.
  const [draft, setDraft] = useState<{ source?: number; image?: string }>();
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
  const environmentId =
    environments.find(({ Id }) => Id === selectedEnvironment)?.Id ??
    environments[0]?.Id;
  const selection = draft?.source === environmentId ? draft : undefined;
  const saved = settingsQuery.data?.RemoteBrowserImage || '';
  const image = selection?.image ?? saved;
  const checks = useBrowserImageChecks(
    environmentId,
    environments.map(({ Id }) => Id),
    selection && image
  );
  const imagesQuery = useBrowserImages(environmentId);

  if (settingsQuery.data === undefined) {
    return null;
  }
  const references = imageReferences(imagesQuery.data || [], saved);
  const missing = !!image && !references.includes(image);
  const saving = mutation.isLoading;
  const sourceReady =
    !!environmentId &&
    imagesQuery.isSuccess &&
    !imagesQuery.isFetching &&
    !missing &&
    checks.statusFor(environmentId) === 'available';
  const canSave = !saving && image !== saved && (!image || sourceReady);
  const options = [
    { value: '', label: 'Not set' },
    ...references.map((value) => ({ value, label: value })),
    ...(missing ? [{ value: image, label: image, disabled: true }] : []),
  ];

  return (
    <Widget id="remote-browser">
      <Widget.Title icon={Monitor} title="Remote browser" />
      <BrowserTabs
        worker={
          <BrowserWorkerSettings
            settings={settingsQuery.data.RemoteBrowserWorker}
          />
        }
      >
        <div className="mb-3">
          <TextTip color="blue">
            Remote browser runs in a separate <code>jlesage/firefox-esr</code>{' '}
            container. One image setting applies to all environments. Changing
            the source discards the unsaved selection.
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
                disabled={saving}
                onChange={(id) => {
                  setDraft(undefined);
                  setSelectedEnvironment(id ?? undefined);
                }}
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
              disabled={saving}
              onChange={(value) =>
                setDraft({ source: environmentId, image: value ?? '' })
              }
              options={options}
              isLoading={imagesQuery.isFetching}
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
              No Firefox ESR image found. Pull this tested image from the Images
              page of the selected environment.{' '}
              <code className="break-all">{testedBrowserImage}</code>
            </Alert>
          )}
          {imagesQuery.isSuccess && missing && (
            <Alert color="warn">
              {image === saved
                ? 'The saved image is unavailable or unsupported on this environment.'
                : 'The selected image is no longer available on this environment.'}{' '}
              Select a jlesage/firefox-esr image or choose Not set to clear it.
            </Alert>
          )}

          {environmentId && (
            <div className="mb-3 flex flex-wrap items-center gap-3">
              <Button
                color="default"
                icon={RefreshCw}
                data-cy="remote-browser-check"
                disabled={saving || imagesQuery.isFetching || checks.isChecking}
                onClick={() => {
                  imagesQuery.refetch();
                  if (selection) checks.refresh();
                  else if (image) setDraft({ source: environmentId });
                }}
              >
                {image ? 'Check environments' : 'Refresh images'}
              </Button>
              {image && (
                <span className="text-muted">
                  Save requires an available image on the source host. Pull it
                  on each other host before opening a session there.
                </span>
              )}
            </div>
          )}
          {environmentId && selection && !!image && (
            <BrowserImageAvailability
              environments={environments}
              sourceId={environmentId}
              statusFor={checks.statusFor}
            />
          )}

          <div className="form-group">
            <div className="col-sm-12">
              <LoadingButton
                type="submit"
                isLoading={saving}
                loadingText="Saving..."
                disabled={!canSave}
                data-cy="remote-browser-save"
              >
                Save remote browser settings
              </LoadingButton>
            </div>
          </div>
        </form>
      </BrowserTabs>
    </Widget>
  );

  async function save() {
    if (!canSave) return;
    // An image can be removed after selection. Check the exact reference on
    // the source daemon immediately before writing the global setting.
    if (image && !(await checks.verifySource())) return;
    mutation.mutate(
      { RemoteBrowserImage: image },
      {
        onSuccess() {
          setDraft(image ? { source: environmentId } : undefined);
          queryClient.invalidateQueries(systemStatusKey);
          notifySuccess('Success', 'Remote browser settings updated');
        },
      }
    );
  }
}

function BrowserTabs({
  children,
  worker,
}: {
  children: ReactNode;
  worker: ReactNode;
}) {
  const tabs = [
    { id: 'browser-image', label: 'Browser image', content: children },
    { id: 'browser-worker', label: 'Browser Worker', content: worker },
  ];
  const [active, setActive] = useState(() =>
    window.location.hash.endsWith('#browser-worker') ? 1 : 0
  );

  useEffect(() => {
    function showLinkedTab() {
      if (window.location.hash.endsWith('#browser-worker')) setActive(1);
      if (window.location.hash.endsWith('#remote-browser')) setActive(0);
    }
    window.addEventListener('hashchange', showLinkedTab);
    return () => window.removeEventListener('hashchange', showLinkedTab);
  }, []);

  function navigate(event: KeyboardEvent, index: number) {
    const targets: Record<string, number> = {
      ArrowLeft: (index + tabs.length - 1) % tabs.length,
      ArrowRight: (index + 1) % tabs.length,
      Home: 0,
      End: tabs.length - 1,
    };
    const next = targets[event.key];
    if (!tabs[next]) return;
    event.preventDefault();
    setActive(next);
    document.getElementById(tabs[next].id)?.focus();
  }

  return (
    <Widget.Body>
      <div role="tablist" aria-label="Remote browser settings" className="mb-4">
        <Tabs.Container>
          {tabs.map(({ id, label }, index) => (
            <Tabs.Item key={id} asChild isActive={index === active}>
              <button
                type="button"
                role="tab"
                id={id}
                data-cy={`${id}-tab`}
                aria-selected={index === active}
                aria-controls={`${id}-panel`}
                tabIndex={index === active ? 0 : -1}
                onClick={() => setActive(index)}
                onKeyDown={(event) => navigate(event, index)}
              >
                {label}
              </button>
            </Tabs.Item>
          ))}
        </Tabs.Container>
      </div>
      {/* Keep each form mounted so switching tabs preserves drafts and image checks. */}
      {tabs.map(({ id, content }, index) => (
        <div
          key={id}
          role="tabpanel"
          id={`${id}-panel`}
          aria-labelledby={id}
          hidden={index !== active}
        >
          {content}
        </div>
      ))}
    </Widget.Body>
  );
}
