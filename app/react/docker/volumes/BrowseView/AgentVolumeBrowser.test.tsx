import { render, screen } from '@testing-library/react';
import { http, HttpResponse } from 'msw';

import { Role } from '@/portainer/users/types';
import { EnvironmentType } from '@/react/portainer/environments/types';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';
import {
  createMockEnvironment,
  createMockUser,
} from '@/react-tools/test-mocks';
import { server } from '@/setup-tests/server';

import { AgentVolumeBrowser } from './AgentVolumeBrowser';

vi.mock('@uirouter/react', async (importOriginal: () => Promise<object>) => ({
  ...(await importOriginal()),
  useCurrentStateAndParams: () => ({ params: { endpointId: 7 } }),
}));

test.each([
  {
    type: EnvironmentType.AgentOnDocker,
    url: 'tcp://agent:9001',
    permission: true,
    upload: true,
    volume: 'data',
    visible: true,
  },
  {
    type: EnvironmentType.Docker,
    url: 'unix:///var/run/docker.sock',
    permission: true,
    upload: true,
    volume: 'data',
    visible: true,
  },
  {
    type: EnvironmentType.Docker,
    url: 'tcp://10.0.0.5:2375',
    permission: true,
    upload: true,
    volume: 'data',
    visible: false,
  },
  {
    type: EnvironmentType.AgentOnDocker,
    url: 'tcp://agent:9001',
    permission: false,
    upload: true,
    volume: 'data',
    visible: false,
  },
  {
    type: EnvironmentType.AgentOnDocker,
    url: 'tcp://agent:9001',
    permission: true,
    upload: false,
    volume: 'data',
    visible: false,
  },
  {
    type: EnvironmentType.AgentOnDocker,
    url: 'tcp://agent:9001',
    permission: true,
    upload: true,
    volume: '',
    visible: false,
  },
])(
  'gates write actions by volume, authorization and environment support %j',
  async ({ type, url, permission, upload, volume, visible }) => {
    const env = createMockEnvironment({
      Id: 7,
      Type: type,
      URL: url,
    });
    server.use(http.get('/api/endpoints/7', () => HttpResponse.json(env)));
    const user = createMockUser({
      Role: Role.Standard,
      StandaloneEndpointRoles: { 7: 'environment-admin' },
      EndpointAuthorizations: {
        7: { DockerAgentBrowseGet: true, DockerAgentBrowsePut: permission },
      },
    });
    const Wrapped = withTestQueryProvider(
      withTestRouter(withUserProvider(AgentVolumeBrowser, user))
    );
    render(
      <Wrapped
        endpointId={7}
        volumeId={volume}
        relativePath="/"
        isRoot
        dataset={[
          { Name: 'notes.txt', Size: 2, ModTime: 10, Dir: false, custom: null },
        ]}
        isUploadAllowed={upload}
        onFileSaved={vi.fn()}
        onGoToParent={vi.fn()}
        onBrowse={vi.fn()}
        onDownload={vi.fn()}
        onDelete={vi.fn()}
        onRename={vi.fn()}
      />
    );

    // A readable file ensures the environment and authorization checks resolved.
    expect(
      await screen.findByRole('button', { name: 'Download' })
    ).toBeEnabled();
    for (const id of [
      'volume-create-directory',
      'docker-agent-file-upload-button',
      'docker-files-edit-text-notes.txt',
    ]) {
      expect(screen.queryAllByTestId(id)).toHaveLength(visible ? 1 : 0);
    }
  }
);
