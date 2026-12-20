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

  function getAgentApiVersion() {
    const state = StateManager.getState();
    return state.endpoint.agentApiVersion;
  }

  function getBrowseService() {
    const agentVersion = getAgentApiVersion();
    return agentVersion > 1 ? Browse : BrowseVersion1;
  }

  function ls(endpointId, volumeId, path) {
    return getBrowseService().ls({ endpointId, volumeID: volumeId, path, version: getAgentApiVersion() }).$promise;
  }

  function get(endpointId, volumeId, path) {
    return getBrowseService().get({ endpointId, volumeID: volumeId, path, version: getAgentApiVersion() }).$promise;
  }

  function deletePath(endpointId, volumeId, path) {
    return getBrowseService().delete({ endpointId, volumeID: volumeId, path, version: getAgentApiVersion() }).$promise;
  }

  function rename(endpointId, volumeId, path, newPath) {
    const payload = {
      CurrentFilePath: path,
      NewFilePath: newPath,
    };
    return getBrowseService().rename({ endpointId, volumeID: volumeId, version: getAgentApiVersion() }, payload).$promise;
  }
}
