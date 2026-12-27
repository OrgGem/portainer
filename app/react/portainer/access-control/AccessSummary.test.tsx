import { render, screen } from '@testing-library/react';
import { vi } from 'vitest';

import { Role, User } from '@/portainer/users/types';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';

import { StandaloneAccessManagement } from './StandaloneAccessManagement/StandaloneAccessManagement';
import { AccessControlPanel } from './AccessControlPanel/AccessControlPanel';
import { ResourceControlType } from './types';

vi.mock('@/react/portainer/environments/environment.service', () => ({
  endpointsByGroup: async (groupId: number) => ({
    value: [{ Id: 5, GroupId: groupId }],
  }),
}));

const admin: User = {
  Id: 1,
  Username: 'admin',
  Role: Role.Admin,
  UseCache: false,
  ThemeSettings: { color: 'auto' },
  EndpointAuthorizations: {},
  StandaloneAccessModes: { 5: 'enforced' },
};

test('an enforced host offers the central editor instead of direct user grants', () => {
  const View = withTestQueryProvider(
    withTestRouter(withUserProvider(StandaloneAccessManagement, admin))
  );
  render(<View entityId={5} scope="endpoint" />);
  expect(screen.getByText('Manage access')).toBeVisible();
  expect(screen.getByText('Check effective access')).toBeVisible();
  expect(screen.queryByText('Assign role')).toBeNull();
});

test('a group containing only enforced hosts hides its legacy grants', async () => {
  const View = withTestQueryProvider(
    withTestRouter(withUserProvider(StandaloneAccessManagement, admin))
  );
  render(<View entityId={2} scope="group" />);
  expect(
    await screen.findByText(/All environments in this group use enforced roles/)
  ).toBeVisible();
  expect(screen.queryByText('Assign role')).toBeNull();
});

test('a regular user sees their permissions without a link to admin or legacy ownership controls', () => {
  const View = withUserProvider(AccessControlPanel, {
    ...admin,
    Role: Role.Standard,
    StandaloneAccessActions: { 5: ['containers.view'] },
  });
  render(
    <View
      environmentId={5}
      resourceType={ResourceControlType.Container}
      resourceId="container"
      onUpdateSuccess={vi.fn()}
    />
  );
  expect(screen.getByText('My environment permissions')).toBeVisible();
  expect(screen.queryByText('Manage access')).toBeNull();
  expect(screen.queryByText('Change ownership')).toBeNull();
});
