import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withUserProvider } from '@/react/test-utils/withUserProvider';
import { server } from '@/setup-tests/server';

import { AccessCenter } from './AccessCenter';
import { AccessData, Change, Domain } from './access';
import { normalizeTarget, togglePermission } from './permissions';

const viewer = {
  ID: 1,
  Version: 1,
  Name: 'Viewer',
  Description: '',
  Enabled: true,
  Permissions: ['environment.view', 'containers.view'],
  Scope: 'all' as const,
  Resources: null,
};
const operator = {
  ...viewer,
  ID: 2,
  Name: 'Operator',
  Permissions: [...viewer.Permissions, 'containers.logs'],
};
const domain: Domain = {
  ID: 5,
  Endpoints: [5, 6],
  Mode: 'comparison',
  Assignments: { 1: 1 },
  Selections: {},
  Roles: [viewer, operator],
  Snapshot: '',
};
const matrix: AccessData = {
  Revision: 7,
  Environments: [
    { ID: 5, Name: 'Local', DomainID: 5, GroupID: 1 },
    { ID: 6, Name: 'Agent', DomainID: 5, GroupID: 2 },
  ],
  Users: [
    { ID: 1, Name: 'admin', Admin: true },
    { ID: 3, Name: 'Bao', Admin: false },
  ],
  Teams: [
    { ID: 1, Name: 'Developers' },
    { ID: 2, Name: 'On-call' },
  ],
  Members: [
    { UserID: 3, TeamID: 1, Source: '' },
    { UserID: 3, TeamID: 2, Source: '' },
  ],
  Pending: [],
  Domains: [domain],
  Templates: [
    { ...operator, Name: 'Helpdesk', ID: 0, Version: 0, Scope: 'selected' },
  ],
  Stacks: [{ ID: 9, Name: 'db', EndpointID: 6 }],
  Features: [
    {
      ID: 'environment.view',
      Name: 'View',
      Group: 'environment',
      Requires: null,
      AdminOnly: false,
    },
    {
      ID: 'containers.view',
      Name: 'View',
      Group: 'containers',
      Requires: ['environment.view'],
      AdminOnly: false,
    },
    {
      ID: 'containers.logs',
      Name: 'Logs',
      Group: 'containers',
      Requires: ['environment.view', 'containers.view'],
      AdminOnly: false,
    },
    {
      ID: 'host.manage',
      Name: 'Manage',
      Group: 'host',
      Requires: ['environment.view'],
      AdminOnly: true,
    },
  ],
  Decisions: {
    5: {
      3: {
        Status: 'allowed',
        Reason: 'inherited',
        RoleID: 1,
        RoleName: 'Viewer',
        Sources: [1],
        SelectedTeamID: 0,
      },
    },
  },
};

async function setup(mode: Domain['Mode'] = 'comparison', pending = false) {
  const previews: Change[] = [];
  const applied: Change[] = [];
  const checks: unknown[] = [];
  server.use(
    http.get('/api/roles/assignments', () =>
      HttpResponse.json({
        ...matrix,
        Revision: 7 + applied.length,
        Pending: pending ? [{ UserID: 3, TeamID: 2, Source: 'LDAP' }] : null,
        Domains: [{ ...domain, Mode: mode }],
      })
    ),
    http.post('/api/roles/preview', async ({ request }) => {
      const change = (await request.json()) as Change;
      previews.push(change);
      const conflict = change.Action === 'assign' && !change.Selections;
      return HttpResponse.json({
        Token: 'preview-' + previews.length,
        RequiresAcknowledgement: true,
        Changes: [
          {
            EndpointID: 5,
            UserID: 3,
            Before: 'Viewer',
            After: conflict ? 'Blocked' : 'Operator',
            Reason: conflict ? 'conflict' : 'selected',
          },
        ],
        Warnings: null,
        Automation: null,
      });
    }),
    http.post('/api/roles/apply', async ({ request }) => {
      applied.push((await request.json()) as Change);
      return HttpResponse.json({ Revision: 8 });
    }),
    http.post('/api/roles/check', async ({ request }) => {
      checks.push(await request.json());
      return HttpResponse.json({
        Mode: mode,
        Decision: { Status: 'denied', Reason: 'scope' },
      });
    }),
    http.get('/api/roles/history', () =>
      HttpResponse.json([
        {
          Revision: 7,
          Action: 'enforce',
          EndpointID: 5,
          ActorID: 1,
          At: 100,
          Reason: 'Cutover',
        },
      ])
    )
  );
  const View = withTestQueryProvider(
    withTestRouter(withUserProvider(AccessCenter))
  );
  render(<View />);
  await screen.findByRole('heading', { name: 'Group assignments' });
  return { user: userEvent.setup(), previews, applied, checks };
}

it('groups aliases and previews a single chosen group before committing any assignment', async () => {
  const { user, previews, applied } = await setup();
  expect(screen.getAllByRole('columnheader')).toHaveLength(2);
  await user.selectOptions(
    screen.getByLabelText('On-call in Local + Agent'),
    '2'
  );
  expect(previews).toHaveLength(0);
  await user.click(screen.getByRole('button', { name: 'Review changes' }));
  const select = await screen.findByRole('combobox', {
    name: /Choose one group/,
  });
  expect(screen.getByRole('button', { name: 'Apply changes' })).toBeDisabled();
  expect(applied).toHaveLength(0);
  await user.selectOptions(select, '2');
  await waitFor(() =>
    expect(
      screen.queryByRole('combobox', { name: /Choose one group/ })
    ).toBeNull()
  );
  expect(screen.getByRole('button', { name: 'Apply changes' })).toBeDisabled();
  await user.click(
    await screen.findByRole('checkbox', { name: /reviewed the access/ })
  );
  await user.click(screen.getByRole('button', { name: 'Apply changes' }));
  await screen.findByText(/Access updated/);
  expect(previews).toHaveLength(2);
  expect(applied).toEqual([
    {
      Revision: 7,
      Action: 'assign',
      Assignments: [{ EndpointID: 5, RoleID: 2, TeamID: 2 }],
      Selections: [{ EndpointID: 5, TeamID: 2, UserID: 3 }],
      Acknowledge: true,
      Token: 'preview-2',
    },
  ]);
});

it('copies a template with a stack bound to its actual alias and no administrator permissions', async () => {
  const { user, previews, applied } = await setup();
  await user.click(screen.getByRole('button', { name: 'Roles & permissions' }));
  await user.selectOptions(
    screen.getByLabelText('Start from template'),
    'Helpdesk'
  );
  const table = within(
    screen.getByRole('table', { name: 'Permissions by role' })
  );
  expect(table.queryByRole('checkbox', { name: /Host/ })).toBeNull();
  expect(
    table.getByRole('checkbox', { name: 'Environment · View for Helpdesk' })
  ).toBeDisabled();
  await user.selectOptions(screen.getByLabelText('Select stack'), '9');
  await user.click(screen.getByRole('button', { name: 'Add resource' }));
  await user.click(screen.getByRole('button', { name: 'Review changes' }));
  await screen.findByRole('checkbox', { name: /reviewed the access/ });
  expect(previews[0]).toMatchObject({
    Action: 'role.create',
    EndpointID: 5,
    Role: {
      ID: 0,
      Version: 0,
      Resources: [{ Kind: 'stack', ID: '9', EndpointID: 6 }],
    },
  });
  await user.click(screen.getByRole('button', { name: 'Cancel' }));
  expect(applied).toHaveLength(0);
});

it('previews member removal with a refreshed token after an audit reason is added', async () => {
  const { user, previews, applied } = await setup();
  await user.click(screen.getByRole('button', { name: 'Remove Bao' }));
  await user.type(
    await screen.findByLabelText('Reason for the history (optional)'),
    'Rotation'
  );
  await user.click(screen.getByRole('button', { name: 'Update preview' }));
  await waitFor(() =>
    expect(previews[1]).toMatchObject({
      Action: 'member.remove',
      UserID: 3,
      TeamID: 1,
      Reason: 'Rotation',
    })
  );
  expect(applied).toHaveLength(0);
});

it('shows only enforced controls and checks the selected user and action on the server', async () => {
  const { user, checks } = await setup('enforced');
  await user.click(screen.getByRole('button', { name: 'Roles & permissions' }));
  expect(screen.queryByText('Legacy role settings')).toBeNull();
  expect(
    screen.getByRole('button', { name: 'Preview rollback' })
  ).toBeVisible();
  await user.click(screen.getByRole('button', { name: 'Effective access' }));
  await user.selectOptions(screen.getByLabelText('Action'), 'containers.logs');
  await user.click(
    screen.getByRole('checkbox', { name: 'Check a specific resource' })
  );
  await user.selectOptions(screen.getByLabelText('Select stack'), '9');
  await user.click(screen.getByRole('button', { name: 'Check access' }));
  expect(await screen.findByRole('status')).toHaveTextContent('denied · scope');
  expect(checks).toEqual([
    {
      EndpointID: 5,
      UserID: 3,
      Action: 'containers.logs',
      Target: { Kind: 'stack', ID: '9', EndpointID: 6 },
    },
  ]);
  await user.click(screen.getByRole('button', { name: 'History' }));
  expect(await screen.findByText('Cutover')).toBeVisible();
  expect(
    screen.getByRole('button', { name: 'Preview rollback' })
  ).toBeVisible();
});

it('keeps permission prerequisites and native Docker resource IDs consistent', () => {
  const granted = togglePermission(
    matrix.Features,
    [],
    'containers.logs',
    true
  );
  expect(granted.sort()).toEqual([
    'containers.logs',
    'containers.view',
    'environment.view',
  ]);
  expect(
    togglePermission(matrix.Features, granted, 'containers.view', false)
  ).toEqual(['environment.view']);
  expect(togglePermission(matrix.Features, [], 'host.manage', true)).toEqual(
    []
  );
  expect(
    normalizeTarget({ Kind: 'container', ID: 'abc', EndpointID: 5 })
  ).toEqual({ Kind: 'container', ID: 'abc' });
});

it('does not enforce a migration until the administrator reviews and confirms the impact', async () => {
  const { user, previews, applied } = await setup();
  await user.click(screen.getByRole('button', { name: 'Roles & permissions' }));
  await user.click(screen.getByRole('button', { name: 'Preview enforcement' }));
  await screen.findByRole('checkbox', { name: /reviewed the access/ });
  expect(previews).toEqual([{ Revision: 7, Action: 'enforce', EndpointID: 5 }]);
  expect(screen.getByRole('button', { name: 'Apply changes' })).toBeDisabled();
  await user.click(screen.getByRole('button', { name: 'Cancel' }));
  expect(applied).toHaveLength(0);
});

it('requires a preview before accepting a pending external membership', async () => {
  const { user, previews, applied } = await setup('enforced', true);
  await user.click(screen.getByRole('button', { name: 'Review approval' }));
  await screen.findByRole('checkbox', { name: /reviewed the access/ });
  expect(previews).toEqual([
    { Revision: 7, Action: 'member.add', UserID: 3, TeamID: 2 },
  ]);
  expect(applied).toHaveLength(0);
});
