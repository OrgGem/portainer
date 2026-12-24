import angular from 'angular';

angular.module('portainer.agent').factory('VolumeBrowserService', VolumeBrowserServiceFactory);

/* @ngInject */
function VolumeBrowserServiceFactory(StateManager, Browse, BrowseVersion1) {
  return {
    ls,
    get,
    delete: deletePath,
    rename,
  };

  function getBrowseApiVersion() {
    const state = StateManager.getState();
    if (state.endpoint.mode?.agentProxy) {
      return state.endpoint.agentApiVersion;
    }
    if (state.endpoint.type === 1) {
      return 2;
    }
    return state.endpoint.agentApiVersion;
  }

  function getBrowseService() {
    const browseVersion = getBrowseApiVersion();
    return browseVersion > 1 ? Browse : BrowseVersion1;
  }

  function ls(endpointId, volumeId, path) {
    return getBrowseService().ls({ endpointId, volumeID: volumeId, path, version: getBrowseApiVersion() }).$promise;
  }

  function get(endpointId, volumeId, path) {
    return getBrowseService().get({ endpointId, volumeID: volumeId, path, version: getBrowseApiVersion() }).$promise;
  }

  function deletePath(endpointId, volumeId, path) {
    return getBrowseService().delete({ endpointId, volumeID: volumeId, path, version: getBrowseApiVersion() }).$promise;
  }

  function rename(endpointId, volumeId, path, newPath) {
    const payload = {
      CurrentFilePath: path,
      NewFilePath: newPath,
    };
    return getBrowseService().rename({ endpointId, volumeID: volumeId, version: getBrowseApiVersion() }, payload).$promise;
  }
}
