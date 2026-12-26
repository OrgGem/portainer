import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { RuntimeResourcePolicyPanel } from './RuntimeResourcePolicyPanel';
import {
  capacityAtFullLimits,
  defaultPolicy,
  policyValidation,
} from './runtimeResourcePolicy';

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

function saveButton() {
  return screen.getByRole('button', { name: 'Save container limits' });
}

function policySwitch() {
  return screen.getByLabelText('Automatically limit containers');
}

function change(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}

test('keeps legacy settings off and submits only the selected resource policy', async () => {
  const updates = recordUpdates();
  const Panel = withTestQueryProvider(RuntimeResourcePolicyPanel);
  render(<Panel />);
  expect(policySwitch()).not.toBeChecked();
  expect(saveButton()).toBeDisabled();
  expect(screen.getByLabelText('CPU per container (%)')).toBeEnabled();
  expect(screen.getByText('Global enforcement is off')).toBeVisible();

  fireEvent.click(policySwitch());
  expect(screen.getByLabelText('CPU per container (%)')).toHaveValue(20);
  expect(screen.getByLabelText('Memory per container (%)')).toHaveValue(10);
  expect(screen.getByLabelText('Host CPU budget (%)')).toHaveValue(80);
  expect(screen.getByLabelText('Host memory budget (%)')).toHaveValue(80);
  expect(screen.getByText(/4 containers per host/)).toBeVisible();
  change('Writable layer per container (MiB)', '256');
  change('Host disk budget (MiB)', '640');
  change('Size per log file (MiB)', '12');
  expect(await screen.findByText(/2 containers per host/)).toBeVisible();
  await waitFor(() => expect(saveButton()).toBeEnabled());
  fireEvent.click(saveButton());
  await waitFor(() =>
    expect(updates).toEqual([
      {
        RuntimeResourcePolicy: {
          ...defaultPolicy,
          Enabled: true,
          DiskLimitMiB: 256,
          HostDiskMiB: 640,
          LogSizeMiB: 12,
        },
      },
    ])
  );
});

test('requires host budgets to cover the per-container limits', async () => {
  const Panel = withTestQueryProvider(RuntimeResourcePolicyPanel);
  render(<Panel policy={{ ...defaultPolicy, Enabled: true }} />);
  change('Host CPU budget (%)', '12');
  expect(await screen.findByText(/host CPU budget must cover/)).toBeVisible();
  expect(saveButton()).toBeDisabled();
  expect(screen.queryByText(/Estimated capacity/)).not.toBeInTheDocument();
  change('CPU per container (%)', '12');
  expect(await screen.findByText(/1 container per host/)).toBeVisible();
  change('Host disk budget (MiB)', '512');
  expect(await screen.findByText(/Set a per-container quota/)).toBeVisible();
  expect(saveButton()).toBeDisabled();
  change('Writable layer per container (MiB)', '1024');
  expect(await screen.findByText(/host disk budget must cover/)).toBeVisible();
  expect(saveButton()).toBeDisabled();
  change('Writable layer per container (MiB)', '256');
  await waitFor(() => expect(saveButton()).toBeEnabled());
});

test('can turn off a saved policy without persisting invalid draft values', async () => {
  const updates = recordUpdates();
  const Panel = withTestQueryProvider(RuntimeResourcePolicyPanel);
  const policy = { ...defaultPolicy, Enabled: true, MemoryPercent: 50 };
  render(<Panel policy={policy} />);
  expect(policySwitch()).toBeChecked();
  expect(screen.getByLabelText('Memory per container (%)')).toHaveValue(50);
  change('Host memory budget (%)', '49');
  expect(
    await screen.findByText(/host memory budget must cover/)
  ).toBeVisible();
  fireEvent.click(policySwitch());
  await waitFor(() => expect(saveButton()).toBeEnabled());
  fireEvent.click(saveButton());
  await waitFor(() =>
    expect(updates).toEqual([
      { RuntimeResourcePolicy: { ...policy, Enabled: false } },
    ])
  );
});

test.each([
  { CPUPercent: 0 },
  { MemoryPercent: 0.5 },
  { HostCPUPercent: 101 },
  { HostMemoryPercent: 0 },
  { HostMemoryPercent: 9 },
  { DiskLimitMiB: 63 },
  { DiskLimitMiB: 1048577 },
  { DiskLimitMiB: 64, HostDiskMiB: 16777217 },
  { HostDiskMiB: -1 },
  { LogSizeMiB: -1 },
  { LogSizeMiB: 1025 },
])('rejects an invalid resource policy %j', async (invalid) => {
  expect(
    await policyValidation.isValid({
      ...defaultPolicy,
      Enabled: true,
      ...invalid,
    })
  ).toBe(false);
});

test('allows a writable layer quota without setting a host disk budget', async () => {
  const policy = {
    ...defaultPolicy,
    Enabled: true,
    DiskLimitMiB: 64,
    LogSizeMiB: 1024,
  };
  expect(await policyValidation.isValid(policy)).toBe(true);
  expect(capacityAtFullLimits(policy)).toBe(4);
});

test('edits ceilings used by Static and Hybrid without turning on global enforcement', async () => {
  const updates = recordUpdates();
  const Panel = withTestQueryProvider(RuntimeResourcePolicyPanel);
  render(<Panel policy={defaultPolicy} />);
  expect(policySwitch()).not.toBeChecked();
  change('CPU per container (%)', '36');
  change('Host memory budget (%)', '70');
  await waitFor(() => expect(saveButton()).toBeEnabled());
  fireEvent.click(saveButton());
  await waitFor(() =>
    expect(updates).toEqual([
      {
        RuntimeResourcePolicy: {
          ...defaultPolicy,
          Enabled: false,
          CPUPercent: 36,
          HostMemoryPercent: 70,
        },
      },
    ])
  );
  expect(policySwitch()).not.toBeChecked();
});
