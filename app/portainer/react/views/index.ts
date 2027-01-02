import angular from 'angular';

import { GlobalMonitoring } from '@/react/docker/components/ResourceUsage/Monitoring';
import { TrafficView } from '@/react/portainer/traffic/TrafficView';
import { NetworkMapView } from '@/react/portainer/network-map/NetworkMapView';
import { ImageSyncView } from '@/react/portainer/image-sync/ImageSyncView';
import { LogMappingsView } from '@/react/portainer/log-mappings/LogMappingsView';
import { HomeView } from '@/react/portainer/HomeView';
import { VaultMappingsView } from '@/react/portainer/vault-mappings/VaultMappingsView';
import { withCurrentUser } from '@/react-tools/withCurrentUser';
import { r2a } from '@/react-tools/react2angular';
import { withReactQuery } from '@/react-tools/withReactQuery';
import { withUIRouter } from '@/react-tools/withUIRouter';
import { CreateUserAccessToken } from '@/react/portainer/account/CreateAccessTokenView';
import { EdgeComputeSettingsView } from '@/react/portainer/settings/EdgeComputeView/EdgeComputeSettingsView';
import { InitEdgeView } from '@/react/portainer/init/InitEdgeView/InitEdgeView';
import { SettingsView } from '@/react/portainer/settings/SettingsView/SettingsView';
import { CreateHelmRepositoriesView } from '@/react/portainer/account/helm-repositories/CreateHelmRepositoryView';

import { wizardModule } from './wizard';
import { teamsModule } from './teams';
import { updateSchedulesModule } from './update-schedules';
import { environmentGroupModule } from './env-groups';
import { registriesModule } from './registries';
import { activityLogsModule } from './activity-logs';
import { templatesModule } from './templates';
import { usersModule } from './users';
import { environmentsModule } from './environments';
import { gitopsViewsModule } from './gitops';

export const viewsModule = angular
  .module('portainer.app.react.views', [
    wizardModule,
    teamsModule,
    updateSchedulesModule,
    environmentGroupModule,
    registriesModule,
    activityLogsModule,
    templatesModule,
    usersModule,
    environmentsModule,
    gitopsViewsModule,
  ])
  .component(
    'homeView',
    r2a(withUIRouter(withReactQuery(withCurrentUser(HomeView))), [])
  )
  .component(
    'globalMonitoring',
    r2a(withUIRouter(withReactQuery(withCurrentUser(GlobalMonitoring))), [])
  )
  .component(
    'imageSyncView',
    r2a(withUIRouter(withReactQuery(withCurrentUser(ImageSyncView))), [])
  )
  .component(
    'networkMapView',
    r2a(withUIRouter(withReactQuery(withCurrentUser(NetworkMapView))), [])
  )
  .component(
    'trafficView',
    r2a(withUIRouter(withReactQuery(withCurrentUser(TrafficView))), [])
  )
  .component(
    'logMappingsView',
    r2a(withUIRouter(withReactQuery(withCurrentUser(LogMappingsView))), [])
  )
  .component(
    'vaultMappingsView',
    r2a(withUIRouter(withReactQuery(withCurrentUser(VaultMappingsView))), [])
  )
  .component(
    'createUserAccessToken',
    r2a(
      withReactQuery(withCurrentUser(withUIRouter(CreateUserAccessToken))),
      []
    )
  )
  .component(
    'settingsEdgeCompute',
    r2a(
      withUIRouter(withReactQuery(withCurrentUser(EdgeComputeSettingsView))),
      ['onSubmit', 'settings']
    )
  )
  .component(
    'initEdgeView',
    r2a(withUIRouter(withReactQuery(withCurrentUser(InitEdgeView))), [])
  )
  .component(
    'settingsView',
    r2a(withUIRouter(withReactQuery(withCurrentUser(SettingsView))), [])
  )
  .component(
    'createHelmRepositoryView',
    r2a(
      withUIRouter(withReactQuery(withCurrentUser(CreateHelmRepositoriesView))),
      []
    )
  ).name;
