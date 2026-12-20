import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { EnvironmentType } from '@/react/portainer/environments/types';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withUserProvider } from '@/react/test-utils/withUserProvider';
import { createMockEnvironment } from '@/react-tools/test-mocks';
import { server } from '@/setup-tests/server';

import { StackServicesDatatable } from './StackServicesDatatable';

vi.mock('@/react/hooks/useEnvironmentId', () => ({
  useEnvironmentId: () => 7,
}));

vi.mock('@/react/docker/services/ListView/ServicesDatatable', () => ({
  ServicesDatatable: () => null,
}));

function replica(id: string, node: string, stack: string, volume: string) {
  return {
    Id: id.repeat(64),
    Names: [`/${stack}_db.${id}`],
    Labels: { 'com.docker.stack.namespace': stack },
    Portainer: { Agent: { NodeName: node } },
    State: 'running',
    Status: 'Up 1 minute',
    Mounts: [
      {
        Type: 'volume',
        Name: volume,
        Driver: 'local',
        Destination: '/data',
        RW: true,
      },
    ],
  };
}

test('filters by Swarm namespace and routes same-name volumes to each replica node', async () => {
  const user = userEvent.setup();
  const first = replica('a', 'worker-1', 'orders', 'db-data');
  const second = replica('b', 'worker-2', 'orders', 'db-data');
  const other = replica('c', 'worker-1', 'orders-backup', 'backup-data');
  const env = createMockEnvironment({
    Id: 7,
    Type: EnvironmentType.AgentOnDocker,
  });
  server.use(
    http.get('/api/endpoints/7', () => HttpResponse.json(env)),
    http.get('/api/endpoints/7/docker/services', () => HttpResponse.json([])),
    http.get('/api/endpoints/7/docker/tasks', () => HttpResponse.json([])),
    http.get('/api/endpoints/7/docker/containers/json', () =>
      HttpResponse.json([first, second, other])
    )
  );
  const Wrapped = withTestQueryProvider(
    withTestRouter(withUserProvider(StackServicesDatatable), {
      stateConfig: [
        {
          name: 'docker',
          url: '/:endpointId/docker',
        },
        { name: 'docker.containers', url: '/containers' },
        { name: 'docker.containers.container', url: '/:id?nodeName' },
        { name: 'docker.volumes', url: '/volumes' },
        { name: 'docker.volumes.volume', url: '/:id?nodeName' },
      ],
    })
  );
  render(<Wrapped name="orders" />);

  const links = await screen.findAllByRole('link', { name: 'db-data' });
  expect(links).toHaveLength(2);
  expect(links.map((link) => link.getAttribute('href'))).toEqual(
    expect.arrayContaining([
      expect.stringContaining('/7/docker/volumes/db-data?nodeName=worker-1'),
      expect.stringContaining('/7/docker/volumes/db-data?nodeName=worker-2'),
    ])
  );
  expect(screen.queryByText('backup-data')).not.toBeInTheDocument();
  const filter = screen.getByRole('combobox', {
    name: 'Filter volumes by container',
  });
  expect(
    within(filter).queryByRole('option', { name: /orders-backup/ })
  ).not.toBeInTheDocument();

  await user.selectOptions(filter, second.Id);
  expect(screen.getByRole('link', { name: 'orders_db.b' })).toHaveAttribute(
    'href',
    expect.stringContaining(
      `/7/docker/containers/${second.Id}?nodeName=worker-2`
    )
  );
  expect(screen.getByRole('link', { name: 'db-data' })).toHaveAttribute(
    'href',
    expect.stringContaining('/7/docker/volumes/db-data?nodeName=worker-2')
  );
});
