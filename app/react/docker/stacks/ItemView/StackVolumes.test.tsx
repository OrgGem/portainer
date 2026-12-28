import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { HttpResponse } from 'msw';

import { EnvironmentType } from '@/react/portainer/environments/types';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';
import {
  createMockEnvironment,
  createMockUser,
} from '@/react-tools/test-mocks';
import { http, server } from '@/setup-tests/server';

import { StackContainer } from './getStackVolumes';
import { StackVolumes } from './StackVolumes';

const environment = createMockEnvironment({ Id: 8 });
const container: StackContainer = {
  Id: '1'.repeat(64),
  Names: ['web'],
  NodeName: '',
  Mounts: [
    {
      Type: 'volume',
      Name: 'site',
      Driver: 'local',
      Destination: '/site',
      RW: false,
    },
    {
      Type: 'volume',
      Name: 'site',
      Driver: 'local',
      Destination: '/preview',
      Mode: 'ro,z',
    },
    { Type: 'bind', Source: '/local/logs', Destination: '/logs' },
    { Type: 'tmpfs', Destination: '/tmp' },
    { Type: 'volume', Destination: '/missing-name' },
  ],
};

function wrapped(user = createMockUser({ Role: 2 })) {
  return withTestQueryProvider(
    withTestRouter(withUserProvider(StackVolumes, user), {
      stateConfig: [
        { name: 'docker', url: '/:endpointId/docker' },
        { name: 'docker.volumes', url: '/volumes' },
        { name: 'docker.volumes.volume', url: '/:id?nodeName' },
        { name: 'docker.volumes.volume.browse', url: '/browse' },
        { name: 'docker.containers', url: '/containers' },
        { name: 'docker.containers.container', url: '/:id?nodeName' },
      ],
    })
  );
}

test('keeps one volume link per node with all mounts, access modes and full Docker IDs', async () => {
  const user = userEvent.setup();
  const anonymous = 'a'.repeat(64);
  const Wrapped = wrapped();
  render(
    <Wrapped
      environment={environment}
      isError={false}
      containers={[
        container,
        {
          Id: '2'.repeat(64),
          Names: ['writer'],
          NodeName: '',
          Mounts: [
            {
              Type: 'volume',
              Name: 'site',
              Driver: 'local',
              Destination: '/files',
              RW: true,
            },
            { Type: 'volume', Name: anonymous, Destination: '/cache' },
          ],
        },
      ]}
    />
  );
  const table = within(
    screen.getByRole('table', { name: 'Related volumes table' })
  );
  const site = table.getByRole('link', { name: 'site' });
  expect(site).toHaveAttribute(
    'href',
    expect.stringContaining('/8/docker/volumes/site')
  );
  expect(site.closest('td')).toHaveAttribute('rowspan', '3');
  expect(table.getByTitle(anonymous)).toHaveAttribute(
    'href',
    expect.stringContaining(`/8/docker/volumes/${anonymous}`)
  );
  expect(table.getAllByRole('link', { name: 'web' })[0]).toHaveAttribute(
    'href',
    expect.stringContaining(`/8/docker/containers/${container.Id}`)
  );
  expect(table.getAllByText('Read-only')).toHaveLength(2);
  expect(table.getByText('Read/write')).toBeVisible();
  expect(
    table.queryByText(/\/logs|\/tmp|missing-name/)
  ).not.toBeInTheDocument();
  expect(table.queryByText('Browse')).not.toBeInTheDocument();
  await user.type(
    screen.getByRole('textbox', { name: 'Search input' }),
    '/preview'
  );
  await waitFor(() =>
    expect(table.queryByTitle(anonymous)).not.toBeInTheDocument()
  );
  await screen.findByText('site');
  expect(await screen.findByText('/files')).toBeVisible();
  await user.type(
    screen.getByRole('textbox', { name: 'Search input' }),
    '-missing'
  );
  expect(await screen.findByText('No matching volumes.')).toBeVisible();
});

test('hides Browse for a restricted Agent user and handles empty mounts and query errors', () => {
  const Wrapped = wrapped();
  const agent = createMockEnvironment({ Type: EnvironmentType.AgentOnDocker });
  const view = render(
    <Wrapped environment={agent} isError={false} containers={[container]} />
  );
  expect(screen.getByText('site')).toBeVisible();
  expect(screen.queryByText('Browse')).not.toBeInTheDocument();
  view.rerender(
    <Wrapped
      environment={agent}
      isError={false}
      containers={[{ ...container, Mounts: [] }]}
    />
  );
  expect(
    screen.getByText('No Docker volumes mounted by this stack.')
  ).toBeVisible();
  view.rerender(<Wrapped environment={agent} isError />);
  expect(
    screen.getByText('Unable to load the stack containers.')
  ).toBeVisible();
});

test('gates Browse button on actual volumes.files authorization for standalone roles', async () => {
  const agent = createMockEnvironment({
    Id: 8,
    Type: EnvironmentType.AgentOnDocker,
    SecuritySettings: {
      ...environment.SecuritySettings,
      allowVolumeBrowserForRegularUsers: false,
    },
  });
  server.use(http.get('/api/endpoints/8', () => HttpResponse.json(agent)));

  // Standalone Environment Admin with volumes.files enabled (DockerAgentBrowseList=true) sees Browse
  // even when allowVolumeBrowserForRegularUsers is false.
  const Allowed = wrapped(
    createMockUser({
      Role: 2,
      StandaloneEndpointRoles: { 8: 'environment-admin' },
      EndpointAuthorizations: { 8: { DockerAgentBrowseList: true } },
    })
  );
  const { unmount } = render(
    <Allowed environment={agent} isError={false} containers={[container]} />
  );
  expect(await screen.findByRole('link', { name: 'Browse' })).toBeVisible();
  unmount();

  // Standalone Environment Admin with volumes.files disabled (DockerAgentBrowseList absent/false)
  // does not see Browse even when allowVolumeBrowserForRegularUsers is true.
  const Denied = wrapped(
    createMockUser({
      Role: 2,
      StandaloneEndpointRoles: { 8: 'environment-admin' },
      EndpointAuthorizations: { 8: {} },
    })
  );
  render(
    <Denied
      environment={{
        ...agent,
        SecuritySettings: {
          ...agent.SecuritySettings,
          allowVolumeBrowserForRegularUsers: true,
        },
      }}
      isError={false}
      containers={[container]}
    />
  );
  expect(
    screen.queryByRole('link', { name: 'Browse' })
  ).not.toBeInTheDocument();
});

test('shows Browse on local unix Docker environments when authorized and hides it on remote TCP Docker', async () => {
  const localDocker = createMockEnvironment({
    Id: 8,
    Type: EnvironmentType.Docker,
    URL: 'unix:///var/run/docker.sock',
  });
  server.use(
    http.get('/api/endpoints/8', () => HttpResponse.json(localDocker))
  );

  const AdminView = wrapped(createMockUser({ Role: 1 }));
  const { unmount } = render(
    <AdminView
      environment={localDocker}
      isError={false}
      containers={[container]}
    />
  );
  expect(await screen.findByRole('link', { name: 'Browse' })).toBeVisible();
  unmount();

  const remoteDocker = createMockEnvironment({
    Id: 8,
    Type: EnvironmentType.Docker,
    URL: 'tcp://10.0.0.5:2375',
  });
  server.use(
    http.get('/api/endpoints/8', () => HttpResponse.json(remoteDocker))
  );
  const RemoteAdminView = wrapped(createMockUser({ Role: 1 }));
  render(
    <RemoteAdminView
      environment={remoteDocker}
      isError={false}
      containers={[container]}
    />
  );
  expect(
    screen.queryByRole('link', { name: 'Browse' })
  ).not.toBeInTheDocument();
});

test('a custom role does not lift the environment volume browser setting', async () => {
  const agent = createMockEnvironment({
    Id: 8,
    Type: EnvironmentType.AgentOnDocker,
  });
  server.use(http.get('/api/endpoints/8', () => HttpResponse.json(agent)));
  const User = wrapped(
    createMockUser({
      Role: 2,
      StandaloneAccessModes: { 8: 'enforced' },
      EndpointAuthorizations: { 8: { DockerAgentBrowseList: true } },
    })
  );
  function withSetting(allowed: boolean) {
    return (
      <User
        environment={{
          ...agent,
          SecuritySettings: {
            ...agent.SecuritySettings,
            allowVolumeBrowserForRegularUsers: allowed,
          },
        }}
        isError={false}
        containers={[container]}
      />
    );
  }

  const view = render(withSetting(true));
  expect(await screen.findByRole('link', { name: 'Browse' })).toBeVisible();

  view.rerender(withSetting(false));
  expect(
    screen.queryByRole('link', { name: 'Browse' })
  ).not.toBeInTheDocument();
});
