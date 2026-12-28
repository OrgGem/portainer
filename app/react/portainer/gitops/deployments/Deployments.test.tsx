import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { HttpResponse } from 'msw';

import { http, server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { Deployments } from './Deployments';

vi.mock('@/portainer/services/notifications', () => ({
  notifySuccess: vi.fn(),
}));

function setup(canReview: boolean, overrides: Record<string, unknown> = {}) {
  const calls: unknown[] = [];
  server.use(
    http.get('/api/stacks/42/git/deployments', () =>
      HttpResponse.json({
        CanReview: canReview,
        ApprovalRequired: true,
        Mode: 'approval',
        Events: null,
        Total: 0,
        WatchPaths: ['api'],
        ...overrides,
      })
    ),
    http.post('/api/stacks/42/git/review', async ({ request }) => {
      calls.push(await request.json());
      return HttpResponse.json({
        Commit: 'abc1234567890123456789012345678901234567',
        ID: 'preview-id',
        Total: 1,
        Files: [{ Path: 'api/compose.yml', Action: 'changed' }],
        Services: [
          {
            Name: 'api',
            Action: 'unchanged',
            Build: { Context: 'src', Dockerfile: 'src/Dockerfile' },
          },
          {
            Name: 'worker',
            Action: 'added',
            Build: { Context: '.', Dockerfile: 'Dockerfile.worker' },
            After: 'team/worker:dev',
          },
          { Name: 'db', Action: 'added', After: 'postgres:17' },
        ],
        Expires: 2000000000,
      });
    })
  );
  const Wrapped = withTestQueryProvider(Deployments);
  render(<Wrapped stackId={42} />);
  return calls;
}

test('read-only history has no approval or configuration actions', async () => {
  setup(false);
  await screen.findByText('No Git operations recorded yet.');
  expect(screen.queryByText('Check changes')).not.toBeInTheDocument();
  expect(screen.getByText(/Deployment mode · Require approval/)).toBeVisible();
  expect(screen.queryByRole('radio')).not.toBeInTheDocument();
  expect(
    screen.queryByText('Save deployment settings')
  ).not.toBeInTheDocument();
});

test('previews the file list and submits only the one-time approval ID', async () => {
  const user = userEvent.setup();
  const calls = setup(true);
  await user.click(
    await screen.findByRole('button', { name: 'Check changes' })
  );
  expect(await screen.findByText('api/compose.yml')).toBeVisible();
  expect(screen.getByText(/Rebuild on deployment/)).toBeVisible();
  expect(screen.getByText('src/Dockerfile')).toBeVisible();
  expect(screen.getByText('src')).toBeVisible();
  expect(screen.getByText('Dockerfile.worker')).toBeVisible();
  expect(screen.getByText('Output image')).toHaveTextContent('team/worker:dev');
  expect(screen.getByText('Candidate image')).toHaveTextContent('postgres:17');
  await user.click(
    screen.getByRole('button', { name: /Approve and deploy abc123456789/ })
  );
  await waitFor(() =>
    expect(calls).toEqual([
      { Action: 'preview' },
      { Action: 'approve', ID: 'preview-id' },
    ])
  );
  expect(screen.queryByText('api/compose.yml')).not.toBeInTheDocument();
});

test('links a reported CI run separately from the retry revision', async () => {
  const user = userEvent.setup();
  const calls = setup(true);
  server.use(
    http.get('/api/stacks/42/git/deployments', () =>
      HttpResponse.json({
        CanReview: true,
        ApprovalRequired: true,
        Mode: 'approval',
        Events: [],
        Total: 0,
        LastAttempt: {
          Status: 'failed',
          Commit: 'abc1234567890123456789012345678901234567',
          Started: 1700000000,
        },
      })
    ),
    http.post('/api/stacks/42/git/review', async ({ request }) => {
      calls.push(await request.json());
      return HttpResponse.json({
        Commit: 'abc1234567890123456789012345678901234567',
        ID: 'retry-id',
        Total: 1,
        CI: { Repository: 'example/app', Commit: 'f'.repeat(40), Run: '123' },
        Expires: 2000000000,
      });
    })
  );
  await user.click(
    await screen.findByRole('button', { name: 'Check changes' })
  );
  expect(await screen.findByRole('link', { name: /Run #123/ })).toHaveAttribute(
    'href',
    'https://github.com/example/app/actions/runs/123'
  );
  await user.click(await screen.findByRole('button', { name: /Retry abc/ }));
  await waitFor(() =>
    expect(calls[1]).toEqual({ Action: 'retry', ID: 'retry-id' })
  );
});

test.each([
  {
    endorsedBy: '',
    canFinalize: false,
    action: 'Give first approval',
    request: 'endorse',
  },
  {
    endorsedBy: 'alice',
    canFinalize: false,
    action: 'Reject',
    request: 'reject',
  },
  {
    endorsedBy: 'alice',
    canFinalize: true,
    action: 'Approve and deploy 123abc',
    request: 'approve',
  },
])(
  'enforces the two-reviewer UI for $request',
  async ({ endorsedBy, canFinalize, action, request }) => {
    const user = userEvent.setup();
    const calls: unknown[] = [];
    server.use(
      http.get('/api/stacks/42/git/deployments', () =>
        HttpResponse.json({
          CanReview: true,
          ApprovalRequired: true,
          Mode: 'approval',
          Events: [],
          Total: 0,
          AwaitingReview: endorsedBy,
          Policy: {
            DualApproval: true,
            Repository: 'example/app',
            PublicKey: 'abc',
            PromoteFrom: 9,
          },
        })
      ),
      http.post('/api/stacks/42/git/review', async ({ request: req }) => {
        calls.push(await req.json());
        return HttpResponse.json({
          Commit: '123abc',
          ID: 'approval',
          Total: 1,
          Expires: 2000000000,
          CI: {
            Verified: true,
            Repository: 'example/app',
            Commit: 'f'.repeat(40),
            Run: '123',
          },
          Promotion: {
            StackID: 9,
            RunID: 'staging-run',
            Commit: '123456789012345',
          },
          EndorsedBy: endorsedBy,
          CanFinalize: canFinalize,
        });
      })
    );
    const Wrapped = withTestQueryProvider(Deployments);
    render(<Wrapped stackId={42} />);
    await user.click(
      await screen.findByRole('button', { name: 'Check changes' })
    );
    expect(await screen.findByText(/Signature verified/)).toBeVisible();
    expect(screen.getByText(/Staging #9 matches/)).toBeVisible();
    expect(
      screen.queryAllByRole('button', { name: /Approve and deploy/ })
    ).toHaveLength(Number(canFinalize));
    expect(
      screen.queryAllByText('Waiting for another administrator')
    ).toHaveLength(Number(!!endorsedBy && !canFinalize));
    await user.click(screen.getByRole('button', { name: action }));
    await waitFor(() =>
      expect(calls[1]).toEqual({ Action: request, ID: 'approval' })
    );
  }
);

test('deployment links use the approved URL for the matching run only', async () => {
  const url = 'https://grafana.example/d/app?var-stack=42&from=100&to=200';
  server.use(
    http.get('/api/stacks/42/git/deployments', () =>
      HttpResponse.json({
        CanReview: false,
        ApprovalRequired: true,
        Mode: 'approval',
        WatchPaths: [],
        Total: 2,
        GrafanaLinks: { a: url },
        Events: ['a', 'b'].map((ID) => ({
          ID,
          Started: 20,
          Finished: 30,
          Trigger: 'deploy',
          Status: 'success',
          Actor: 'tester',
        })),
      })
    )
  );
  const Wrapped = withTestQueryProvider(Deployments);
  render(<Wrapped stackId={42} />);
  const link = await screen.findByRole('link', {
    name: 'View deployment logs',
  });
  expect(link).toHaveAttribute('href', url);
  expect(link).toHaveAttribute('rel', 'noopener noreferrer');
});

test('keeps save enabled on signed CI staging stacks where PromoteFrom is 0', async () => {
  const user = userEvent.setup();
  const calls: unknown[] = [];
  server.use(
    http.get('/api/stacks/42/git/deployments', () =>
      HttpResponse.json({
        CanReview: true,
        ApprovalRequired: true,
        Mode: 'approval',
        WatchPaths: ['deploy/staging'],
        Total: 0,
        Events: [],
        Policy: {
          DualApproval: false,
          Repository: 'org/app',
          Workflow: '.github/workflows/staging.yml@refs/heads/main',
          PublicKey: 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=',
          PromoteFrom: 0,
        },
      })
    ),
    http.post('/api/stacks/42/git/review', async ({ request }) => {
      calls.push(await request.json());
      return HttpResponse.json({});
    })
  );
  const Wrapped = withTestQueryProvider(Deployments);
  render(<Wrapped stackId={42} />);
  const save = await screen.findByRole('button', {
    name: 'Save deployment settings',
  });
  expect(save).toBeEnabled();
  await user.click(save);
  await waitFor(() =>
    expect(calls[0]).toMatchObject({
      Action: 'settings',
      Enabled: true,
      Policy: { PromoteFrom: 0 },
    })
  );
});

test.each([false, true])(
  'the admin can change approval on just the selected Agent stack (initially %s)',
  async (enabled) => {
    const user = userEvent.setup();
    const changes: unknown[] = [];
    server.use(
      http.get('/api/stacks/73/git/deployments', () =>
        HttpResponse.json({
          Agent: true,
          CanReview: true,
          ApprovalRequired: enabled,
          Mode: enabled ? 'approval' : 'manual',
          PollingInterval: '5m',
          WebhookEnabled: true,
          Revision: 8,
          Events: [],
          Total: 0,
        })
      ),
      http.post('/api/stacks/73/git/review', async ({ request }) => {
        changes.push(await request.json());
        return new HttpResponse(null, { status: 204 });
      })
    );
    const Wrapped = withTestQueryProvider(Deployments);
    render(<Wrapped stackId={73} />);
    await screen.findByText('Docker Agent');
    expect(
      screen.getByRole('radio', {
        name: enabled ? 'Require approval' : 'Manual',
      })
    ).toBeChecked();
    expect(changes).toHaveLength(0);
    await user.click(
      screen.getByRole('radio', {
        name: enabled ? 'Manual' : 'Require approval',
      })
    );
    await user.click(
      screen.getByRole('button', { name: 'Save deployment settings' })
    );
    await waitFor(() =>
      expect(changes).toEqual([
        expect.objectContaining({
          Action: 'settings',
          Enabled: !enabled,
          Mode: enabled ? 'manual' : 'approval',
          IdentityID: 0,
          Revision: 8,
        }),
      ])
    );
  }
);

test.each([false, true])(
  'requires an explicit deployment identity for automatic deployment (Agent %s)',
  async (agent) => {
    const user = userEvent.setup();
    const calls = setup(true, {
      Agent: agent,
      Revision: 13,
      PollingInterval: '1m',
      WebhookEnabled: true,
      AutomationRestricted: true,
      IdentityOptions: [{ ID: 27, Username: 'release-bot' }],
      Policy: {
        DualApproval: true,
        PublicKey: 'abc',
        Repository: 'org/api',
        PromoteFrom: 7,
      },
    });
    await user.click(await screen.findByRole('radio', { name: 'Automatic' }));
    expect(screen.getByText(/Source polling · 1m/)).toBeVisible();
    expect(screen.getByText(/Stack webhook · On/)).toBeVisible();
    expect(screen.getByText(/Saving removes the approval/)).toBeVisible();
    expect(screen.queryByText('Watched paths')).toBeNull();
    const save = screen.getByRole('button', {
      name: 'Save deployment settings',
    });
    expect(save).toBeDisabled();
    const identity = screen.getByRole('combobox', {
      name: 'Deployment identity',
    });
    expect(identity).toHaveValue('0');
    await user.selectOptions(identity, 'release-bot');
    expect(save).toBeEnabled();
    await user.click(save);
    await waitFor(() =>
      expect(calls).toEqual([
        {
          Action: 'settings',
          Mode: 'automatic',
          Enabled: false,
          IdentityID: 27,
          Revision: 13,
          Paths: ['api'],
          Policy: {
            DualApproval: false,
            PublicKey: '',
            Repository: '',
            Workflow: '',
            PromoteFrom: 0,
          },
        },
      ])
    );
  }
);

test('blocks a revoked identity and lets an administrator disable automation on just this stack', async () => {
  const user = userEvent.setup();
  const calls = setup(true, {
    Mode: 'automatic',
    ApprovalRequired: false,
    IdentityID: 27,
    IdentityName: 'release-bot',
    IdentityValid: false,
    IdentityOptions: [{ ID: 32, Username: 'other-bot' }],
    PollingInterval: '2m',
  });
  const save = await screen.findByRole('button', {
    name: 'Save deployment settings',
  });
  expect(save).toBeDisabled();
  expect(screen.getByText(/Automatic deployment is blocked/)).toBeVisible();
  expect(screen.getByRole('combobox')).toHaveValue('0');
  await user.click(screen.getByRole('radio', { name: 'Manual' }));
  expect(screen.queryByRole('combobox')).toBeNull();
  await user.click(save);
  await waitFor(() =>
    expect(calls[0]).toMatchObject({
      Mode: 'manual',
      Enabled: false,
      IdentityID: 0,
      Revision: 0,
    })
  );
});

test('flags restricted legacy automation without selecting or assigning any user', async () => {
  const calls = setup(true, {
    Mode: 'automatic',
    LegacyMode: true,
    ApprovalRequired: false,
    AutomationRestricted: true,
    IdentityOptions: null,
    WebhookEnabled: true,
  });
  expect(
    await screen.findByText(
      /Environment policy blocks legacy automatic updates/
    )
  ).toBeVisible();
  expect(screen.getByRole('combobox')).toBeDisabled();
  expect(screen.getByText('No eligible users')).toBeInTheDocument();
  expect(
    screen.getByRole('button', { name: 'Save deployment settings' })
  ).toBeDisabled();
  expect(calls).toEqual([]);
});

test('shows the saved identity and how to enable a trigger when none is configured', async () => {
  setup(true, {
    Mode: 'automatic',
    ApprovalRequired: false,
    IdentityID: 27,
    IdentityName: 'release-bot',
    IdentityValid: true,
    IdentityOptions: [{ ID: 27, Username: 'release-bot' }],
  });
  expect(await screen.findByRole('combobox')).toHaveValue('27');
  expect(screen.getByText(/No trigger configured/)).toBeVisible();
  expect(screen.getByText(/Create a Webhook/)).toBeVisible();
  expect(screen.queryByText(/Automatic deployment is blocked/)).toBeNull();
  expect(
    screen.getByRole('button', { name: 'Save deployment settings' })
  ).toBeEnabled();
});
