import { sortBy } from 'lodash';
import { Copy } from 'lucide-react';
import { useState } from 'react';

import { ImagesyncjobsItem, ImagesyncjobsRequest } from '@api/types.gen';

import { notifySuccess } from '@/portainer/services/notifications';
import { supportsBrowserEnvironment } from '@/react/docker/containers/BrowserView/target';
import { useImages } from '@/react/docker/images/queries/useImages';
import { useEnvironmentList } from '@/react/portainer/environments/queries';
import {
  Environment,
  EnvironmentId,
  EnvironmentType,
} from '@/react/portainer/environments/types';
import { useSettings } from '@/react/portainer/settings/queries';

import { Alert } from '@@/Alert';
import { Button, LoadingButton } from '@@/buttons';
import { Link } from '@@/Link';
import { Checkbox } from '@@/form-components/Checkbox';
import { FormControl } from '@@/form-components/FormControl';
import { Input } from '@@/form-components/Input';
import { PortainerSelect } from '@@/form-components/PortainerSelect';
import { TextTip } from '@@/Tip/TextTip';
import { Widget } from '@@/Widget';

import { formatBytes, usableTags } from './format';
import { PlanTable, willChange } from './PlanTable';
import { useCreateImageSyncJob, useImageSyncPlan } from './queries';

// The same hosts as for browser sessions: standalone Linux Docker on the
// Server's socket or behind an Agent.
const supportsImageSync: (environment: Environment) => boolean =
  supportsBrowserEnvironment;

export function SyncForm() {
  const [sourceId, setSourceId] = useState<EnvironmentId>();
  const [targets, setTargets] = useState<EnvironmentId[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [search, setSearch] = useState('');
  const [overwrite, setOverwrite] = useState(false);
  const [checked, setChecked] = useState<{
    key: string;
    items: ImagesyncjobsItem[];
  }>();

  const environmentsQuery = useEnvironmentList({
    pageLimit: 0,
    types: [EnvironmentType.Docker, EnvironmentType.AgentOnDocker],
  });
  const environments = sortBy(
    environmentsQuery.environments.filter(supportsImageSync),
    (environment) => environment.Name.toLowerCase()
  );
  const bandwidthQuery = useSettings(
    (settings) => settings.ImageSyncBandwidthMBps || 4
  );
  const imagesQuery = useImages(sourceId ?? 0, false, {
    enabled: !!sourceId,
  });
  const plan = useImageSyncPlan();
  const create = useCreateImageSyncJob();

  const images = sortBy(
    (imagesQuery.data ?? [])
      .map((image) => ({ ...image, tags: usableTags(image.tags) }))
      .filter((image) => image.tags.length > 0),
    (image) => image.tags[0]
  );
  const shown = images.filter((image) =>
    image.tags.some((tag) => tag.toLowerCase().includes(search.toLowerCase()))
  );
  const chosen = images.filter((image) => selected.includes(image.id));
  const destinations = environments.filter(({ Id }) => Id !== sourceId);

  const request: ImagesyncjobsRequest = {
    SourceEndpointID: sourceId,
    TargetEndpointIDs: targets,
    Images: chosen.map((image) => ({ ID: image.id, Tags: image.tags })),
    OverwriteTags: overwrite,
  };
  const key = JSON.stringify(request);
  // A check describes the selection it was made for only.
  const items = checked?.key === key ? checked.items : undefined;
  const complete = !!sourceId && targets.length > 0 && chosen.length > 0;
  const busy = plan.isLoading || create.isLoading;
  const allShown =
    shown.length > 0 && shown.every(({ id }) => selected.includes(id));

  return (
    <Widget>
      <Widget.Title icon={Copy} title="Sync images" />
      <Widget.Body>
        <div className="mb-3">
          <TextTip color="blue">
            Images go straight from the source host to each destination, one
            transfer at a time, limited to {bandwidthQuery.data ?? '…'} MB/s.{' '}
            <Link to="portainer.settings" data-cy="image-sync-settings-link">
              Change the limit in Settings
            </Link>
            . Agent environments need the updated Companion Agent, and source
            hosts must be able to reach the Agent port of their destinations.
          </TextTip>
        </div>

        <div className="form-horizontal">
          <FormControl label="Source environment" inputId="image-sync-source">
            <PortainerSelect<number | undefined>
              inputId="image-sync-source"
              data-cy="image-sync-source"
              value={sourceId}
              disabled={busy}
              placeholder="Select the environment to copy from"
              isLoading={environmentsQuery.isLoading}
              onChange={(id) => {
                setSourceId(id ?? undefined);
                setSelected([]);
                setTargets((current) => current.filter((t) => t !== id));
              }}
              options={environments.map(({ Id, Name }) => ({
                value: Id,
                label: Name,
              }))}
            />
          </FormControl>
        </div>

        {sourceId && (
          <>
            <h5>
              Images ({chosen.length} selected
              {chosen.length > 0 &&
                `, ${formatBytes(chosen.reduce((sum, i) => sum + i.size, 0))} on the source`}
              )
            </h5>
            <Input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search by name or tag"
              aria-label="Search images"
              data-cy="image-sync-search"
              className="mb-2"
            />
            {imagesQuery.isError && (
              <Alert color="error">Unable to list the images.</Alert>
            )}
            <div className="mb-3 max-h-80 overflow-y-auto rounded border border-solid border-gray-5 p-2 th-dark:border-gray-8">
              {imagesQuery.isInitialLoading && <span>Loading images…</span>}
              {imagesQuery.isSuccess && shown.length === 0 && (
                <span className="text-muted">No tagged image matches.</span>
              )}
              {shown.length > 0 && (
                <Checkbox
                  id="image-sync-all"
                  data-cy="image-sync-all"
                  label={`Select all shown (${shown.length})`}
                  checked={allShown}
                  disabled={busy}
                  onChange={() => {
                    const ids = shown.map(({ id }) => id);
                    setSelected((current) =>
                      allShown
                        ? current.filter((id) => !ids.includes(id))
                        : Array.from(new Set([...current, ...ids]))
                    );
                  }}
                />
              )}
              {shown.map((image) => (
                <Checkbox
                  key={image.id}
                  id={`image-sync-image-${image.id}`}
                  data-cy={`image-sync-image-${image.tags[0]}`}
                  label={`${image.tags.join(', ')} (${formatBytes(image.size)})`}
                  bold={false}
                  checked={selected.includes(image.id)}
                  disabled={busy}
                  onChange={() =>
                    setSelected((current) => toggle(current, image.id))
                  }
                />
              ))}
            </div>

            <h5>Destinations ({targets.length} selected)</h5>
            <div className="mb-3 flex flex-wrap gap-x-6 gap-y-1">
              {destinations.length === 0 && (
                <span className="text-muted">
                  No other environment can receive images.
                </span>
              )}
              {destinations.map(({ Id, Name }) => (
                <Checkbox
                  key={Id}
                  id={`image-sync-target-${Id}`}
                  data-cy={`image-sync-target-${Name}`}
                  label={Name}
                  bold={false}
                  checked={targets.includes(Id)}
                  disabled={busy}
                  onChange={() => setTargets((current) => toggle(current, Id))}
                />
              ))}
            </div>

            <Checkbox
              id="image-sync-overwrite"
              data-cy="image-sync-overwrite"
              label="Replace a tag that names another image on a destination"
              bold={false}
              checked={overwrite}
              disabled={busy}
              onChange={() => setOverwrite((value) => !value)}
            />
          </>
        )}

        {items && (
          <div className="mt-3">
            <PlanTable items={items} />
          </div>
        )}

        <div className="mt-3 flex flex-wrap gap-2">
          <Button
            color="default"
            disabled={!complete || busy}
            onClick={() =>
              plan.mutate(request, {
                onSuccess: (result) => setChecked({ key, items: result }),
              })
            }
            data-cy="image-sync-check"
          >
            {plan.isLoading ? 'Checking…' : 'Check destinations'}
          </Button>
          <LoadingButton
            isLoading={create.isLoading}
            loadingText="Starting…"
            disabled={!items?.some(willChange) || busy}
            onClick={() =>
              create.mutate(request, {
                onSuccess: () => {
                  setChecked(undefined);
                  setSelected([]);
                  notifySuccess('Success', 'Image sync started');
                },
              })
            }
            data-cy="image-sync-start"
          >
            Start sync
          </LoadingButton>
        </div>
      </Widget.Body>
    </Widget>
  );
}

function toggle<T>(list: T[], value: T) {
  return list.includes(value)
    ? list.filter((item) => item !== value)
    : [...list, value];
}
