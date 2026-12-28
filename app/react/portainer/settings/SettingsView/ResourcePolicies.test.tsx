import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { defaultBuildPolicy } from './BuildPolicyPanel';
import { DeploymentPolicyPanel } from './DeploymentPolicyPanel';
import { ResourcePolicies } from './ResourcePolicies';
import { defaultPolicy } from './runtimeResourcePolicy';

function recordUpdates() {
  const updates: unknown[] = [];
  server.use(
    http.put('/api/settings', async ({ request }) => {
      const body = await request.json();
      updates.push(body);
      return HttpResponse.json(body);
    })
  );
  return updates;
}

test('groups the existing policies and leaves deployment limits off by default', () => {
  const Group = withTestQueryProvider(ResourcePolicies);
  render(
    <Group
      settings={{
        ComposeBuildPolicy: {
          ...defaultBuildPolicy,
          CPUPercent: 23,
          UseLegacyBuild: true,
        },
        RuntimeResourcePolicy: {
          ...defaultPolicy,
          Enabled: true,
          MemoryPercent: 9,
        },
      }}
    />
  );
  const section = screen.getByRole('region', { name: 'Resource Policies' });
  expect(section).toHaveAttribute('id', 'resource-policies');
  const group = within(section);
  expect(group.getByLabelText('CPU limit (%)')).toHaveValue(23);
  expect(group.getByText(/Static and Hybrid hosts reject/)).toBeVisible();
  expect(group.getByLabelText('Memory per container (%)')).toHaveValue(9);
  expect(
    group.getByLabelText('Limit concurrent deployments')
  ).not.toBeChecked();
  expect(group.getByLabelText(/Concurrent deployments/)).toHaveValue(1);
  expect(group.getByLabelText(/Cooldown in seconds/)).toHaveValue(30);
});

test('saves only deployment limits and allows a zero cooldown', async () => {
  const updates = recordUpdates();
  const Panel = withTestQueryProvider(DeploymentPolicyPanel);
  render(<Panel />);
  const enabled = screen.getByLabelText('Limit concurrent deployments');
  const concurrency = screen.getByLabelText(/Concurrent deployments/);
  const cooldown = screen.getByLabelText(/Cooldown in seconds/);
  const save = screen.getByRole('button', { name: 'Save deployment policy' });
  expect(save).toBeDisabled();
  fireEvent.click(enabled);
  fireEvent.change(concurrency, { target: { value: '8' } });
  fireEvent.change(cooldown, { target: { value: '0' } });
  await waitFor(() => expect(save).toBeEnabled());
  fireEvent.click(save);
  await waitFor(() =>
    expect(updates).toEqual([
      {
        DeploymentPolicy: {
          Enabled: true,
          MaxConcurrentDeployments: 8,
          CooldownSeconds: 0,
        },
      },
    ])
  );
});

test('validates integer ranges and preserves saved values when disabling', async () => {
  const updates = recordUpdates();
  const Panel = withTestQueryProvider(DeploymentPolicyPanel);
  const policy = {
    Enabled: true,
    MaxConcurrentDeployments: 2,
    CooldownSeconds: 3600,
  };
  render(<Panel policy={policy} />);
  const save = screen.getByRole('button', { name: 'Save deployment policy' });
  const enabled = screen.getByLabelText('Limit concurrent deployments');
  const concurrency = screen.getByLabelText(/Concurrent deployments/);
  const cooldown = screen.getByLabelText(/Cooldown in seconds/);
  expect(enabled).toBeChecked();
  expect(concurrency).toHaveValue(2);
  expect(cooldown).toHaveValue(3600);
  fireEvent.change(concurrency, { target: { value: '9' } });
  fireEvent.change(cooldown, { target: { value: '0.5' } });
  await waitFor(() =>
    expect(concurrency).toHaveAttribute('aria-invalid', 'true')
  );
  await waitFor(() => expect(cooldown).toHaveAttribute('aria-invalid', 'true'));
  expect(save).toBeDisabled();
  fireEvent.change(concurrency, { target: { value: '2' } });
  fireEvent.change(cooldown, { target: { value: '3600' } });
  fireEvent.click(enabled);
  await waitFor(() => expect(save).toBeEnabled());
  fireEvent.click(save);
  await waitFor(() =>
    expect(updates).toEqual([
      { DeploymentPolicy: { ...policy, Enabled: false } },
    ])
  );
});
