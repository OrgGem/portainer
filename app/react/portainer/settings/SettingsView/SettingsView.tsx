import { useEffect } from 'react';
import angular from 'angular';
import { Gauge } from 'lucide-react';

import { StateManager } from '@/portainer/services/types';

import { PageHeader } from '@@/PageHeader';
import { Button } from '@@/buttons';

import { useSettings } from '../queries';
import { Settings } from '../types';
import { isBE } from '../../feature-flags/feature-flags.service';
import { AppearancePanel } from '../../appearance/AppearancePanel';

import { ApplicationSettingsPanel } from './ApplicationSettingsPanel';
import { BackupSettingsPanel } from './BackupSettingsView';
import { HelmCertPanel } from './HelmCertPanel';
import { HiddenContainersPanel } from './HiddenContainersPanel/HiddenContainersPanel';
import { KubeSettingsPanel } from './KubeSettingsPanel';
import { SSLSettingsPanelWrapper } from './SSLSettingsPanel/SSLSettingsPanel';
import { ExperimentalFeatures } from './ExperimentalFeatures';
import { ImageSyncPanel } from './ImageSyncPanel';
import { ResourcePolicies } from './ResourcePolicies';
import { RemoteBrowserPanel } from './RemoteBrowserPanel';

export function SettingsView() {
  const settingsQuery = useSettings();

  const loaded = !!settingsQuery.data;
  useEffect(() => {
    if (!loaded) {
      return undefined;
    }
    function scrollToHash() {
      const id = window.location.hash.match(/#!.*#(.*)/)?.[1];
      if (id) {
        document.getElementById(id)?.scrollIntoView();
      }
    }
    scrollToHash();
    window.addEventListener('hashchange', scrollToHash);
    return () => window.removeEventListener('hashchange', scrollToHash);
  }, [loaded]);

  return (
    <>
      <PageHeader title="Settings" breadcrumbs="Settings" reload />

      <div className="mx-4 space-y-4">
        {settingsQuery.data && (
          <>
            <Button
              color="link"
              icon={Gauge}
              data-cy="settings-resource-policies"
              aria-controls="resource-policies"
              onClick={() => {
                const section = document.getElementById('resource-policies');
                section?.focus({ preventScroll: true });
                section?.scrollIntoView();
              }}
            >
              Jump to Resource Policies
            </Button>

            <AppearancePanel
              settings={settingsQuery.data}
              isRefreshing={settingsQuery.isFetching}
            />
            <ApplicationSettingsPanel
              onSuccess={handleSuccess}
              settings={settingsQuery.data}
            />

            <KubeSettingsPanel settings={settingsQuery.data} />
            <ResourcePolicies settings={settingsQuery.data} />
            <RemoteBrowserPanel />
            <ImageSyncPanel
              bandwidth={settingsQuery.data.ImageSyncBandwidthMBps}
            />
          </>
        )}

        <HelmCertPanel />

        <SSLSettingsPanelWrapper />

        {isBE && <ExperimentalFeatures />}

        <HiddenContainersPanel />

        <BackupSettingsPanel />
      </div>
    </>
  );
}

function handleSuccess(settings: Settings) {
  // to sync "outside state" - for angularjs
  // this is a hack, but it works
  // state manager should be replaced with a non angular solution, maybe using zustand
  const $injector = angular.element(document).injector();
  $injector.invoke(
    /* @ngInject */ (StateManager: StateManager) => {
      StateManager?.updateLogo(settings.LogoURL);
      StateManager?.updateSnapshotInterval(settings.SnapshotInterval);
    }
  );
}
