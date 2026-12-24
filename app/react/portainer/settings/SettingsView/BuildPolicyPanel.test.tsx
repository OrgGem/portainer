import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import {
  BuildPolicyPanel,
  buildPolicyValidation,
  defaultBuildPolicy,
} from './BuildPolicyPanel';

test('shows the enforced defaults and saves a shared policy through settings', async () => {
  const payloads: unknown[] = [];
  server.use(
    http.put('/api/settings', async ({ request }) => {
      const body = await request.json();
      payloads.push(body);
      return HttpResponse.json(body);
    })
  );
  const Panel = withTestQueryProvider(BuildPolicyPanel);
  render(<Panel />);
  expect(screen.getByLabelText('CPU limit (%)')).toHaveValue(50);
  const legacyBuildSwitch = screen.getByLabelText('Use legacy Compose build');
  const hostNetworkSwitch = screen.getByLabelText(
    'Allow host networking for managed builds'
  );
  const cgroupSwitch = screen.getByLabelText(
    'Automatically configure private cgroup for builder'
  );
  expect(legacyBuildSwitch).not.toBeChecked();
  expect(hostNetworkSwitch).not.toBeChecked();
  expect(cgroupSwitch).not.toBeChecked();
  fireEvent.click(legacyBuildSwitch);
  fireEvent.click(hostNetworkSwitch);
  fireEvent.click(cgroupSwitch);
  await waitFor(() => expect(legacyBuildSwitch).toBeChecked());
  await waitFor(() => expect(hostNetworkSwitch).toBeChecked());
  await waitFor(() => expect(cgroupSwitch).toBeChecked());
  expect(screen.getByLabelText('Memory limit basis')).toHaveValue('total');
  expect(screen.getByLabelText('Memory limit (%)')).toHaveValue(50);
  expect(screen.getByLabelText('Memory limit (%)')).toHaveAttribute('max', '50');
  expect(screen.getByLabelText('Concurrent builds per host')).toHaveValue(1);
  fireEvent.change(screen.getByLabelText('Memory limit basis'), {
    target: { value: 'available' },
  });
  await waitFor(() =>
    expect(screen.getByLabelText('Memory limit (%)')).toHaveAttribute(
      'max',
      '90'
    )
  );
  fireEvent.change(screen.getByLabelText('Memory limit (%)'), {
    target: { value: '80' },
  });
  fireEvent.change(screen.getByLabelText('CPU limit (%)'), {
    target: { value: '25' },
  });
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Save build policy' })
    ).toBeEnabled()
  );
  fireEvent.click(screen.getByRole('button', { name: 'Save build policy' }));
  await waitFor(() =>
    expect(payloads).toEqual([
      {
        ComposeBuildPolicy: {
          CPUPercent: 25,
          MemoryPercent: 80,
          MemoryBasis: 'available',
          MaxConcurrentBuilds: 1,
          AutoConfigureBuilderCgroup: true,
          AllowHostNetwork: true,
          UseLegacyBuild: true,
        },
      },
    ])
  );
});

test.each([
  { CPUPercent: 51 },
  { MemoryPercent: 51 },
  { MemoryBasis: 'total' as const, MemoryPercent: 51 },
  { MemoryBasis: 'available' as const, MemoryPercent: 91 },
  { MemoryBasis: 'available' as const, MemoryPercent: 0 },
  { MemoryBasis: 'free' as never, MemoryPercent: 50 },
  { CPUPercent: 0 },
  { MemoryPercent: -1 },
  { CPUPercent: 1.5 },
  { MaxConcurrentBuilds: 0 },
  { MaxConcurrentBuilds: 9 },
])('rejects a policy outside the enforced budget: %j', async (invalid) => {
  expect(
    await buildPolicyValidation.isValid({ ...defaultBuildPolicy, ...invalid })
  ).toBe(false);
});

test('allows up to 90% memory when using available host memory basis', async () => {
  expect(
    await buildPolicyValidation.isValid({
      ...defaultBuildPolicy,
      MemoryBasis: 'available',
      MemoryPercent: 90,
    })
  ).toBe(true);
});

test('loads persisted policy values', () => {
  const Panel = withTestQueryProvider(BuildPolicyPanel);
  render(
    <Panel
      policy={{
        CPUPercent: 20,
        MemoryPercent: 75,
        MemoryBasis: 'available',
        MaxConcurrentBuilds: 2,
        AutoConfigureBuilderCgroup: true,
        AllowHostNetwork: true,
        UseLegacyBuild: true,
      }}
    />
  );
  expect(screen.getByLabelText('CPU limit (%)')).toHaveValue(20);
  expect(screen.getByLabelText('Memory limit basis')).toHaveValue('available');
  expect(screen.getByLabelText('Memory limit (%)')).toHaveValue(75);
  expect(screen.getByLabelText('Memory limit (%)')).toHaveAttribute('max', '90');
  expect(screen.getByLabelText('Concurrent builds per host')).toHaveValue(2);
  expect(screen.getByLabelText('Use legacy Compose build')).toBeChecked();
  expect(
    screen.getByLabelText('Allow host networking for managed builds')
  ).toBeChecked();
  expect(
    screen.getByLabelText('Automatically configure private cgroup for builder')
  ).toBeChecked();
});

test('defaults missing persisted MemoryBasis to total', () => {
  const Panel = withTestQueryProvider(BuildPolicyPanel);
  render(
    <Panel
      policy={{
        CPUPercent: 20,
        MemoryPercent: 30,
        MaxConcurrentBuilds: 2,
        AutoConfigureBuilderCgroup: false,
        AllowHostNetwork: false,
        UseLegacyBuild: false,
      }}
    />
  );
  expect(screen.getByLabelText('Memory limit basis')).toHaveValue('total');
  expect(screen.getByLabelText('Memory limit (%)')).toHaveAttribute('max', '50');
});

test('shows validation error and disables save when switching back to total with memory above 50%', async () => {
  const Panel = withTestQueryProvider(BuildPolicyPanel);
  render(
    <Panel
      policy={{
        CPUPercent: 20,
        MemoryPercent: 80,
        MemoryBasis: 'available',
        MaxConcurrentBuilds: 1,
        AutoConfigureBuilderCgroup: false,
        AllowHostNetwork: false,
        UseLegacyBuild: false,
      }}
    />
  );
  fireEvent.change(screen.getByLabelText('Memory limit basis'), {
    target: { value: 'total' },
  });
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Save build policy' })
    ).toBeDisabled()
  );
  expect(
    await screen.findByText(/Memory percentage must be less than or equal to 50/i)
  ).toBeVisible();
});
