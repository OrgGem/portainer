import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { vi } from 'vitest';

import { server } from '@/setup-tests/server';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';

import { HostExport } from './HostExport';
import { changeCodec, presets, Rule } from './format';

const url = '/api/stacks/log-mappings/runtime';
const rule: Rule = {
  ID: 'abc',
  SourceName: 'shop',
  SourceID: 'stack/1/2',
  Version: 2,
  Previous: null,
  Definition: {
    Stream: 'both',
    Parser: 'json',
    Path: 'orders',
    TemplateID: 'http',
    DestinationID: 'host',
    Service: 'api',
    Format: presets[1].Format,
  },
};
test.each(['CSV', 'LOG'])('exports one replica as %s', async (codec) => {
  const saved = {
    ...rule,
    Definition: {
      ...rule.Definition,
      Format: changeCodec(rule.Definition.Format, codec),
    },
  };
  const sent: unknown[] = [];
  server.use(
    http.get(url, () =>
      HttpResponse.json({
        HostReady: true,
        VectorRunning: false,
        Job: {},
        Live: {},
      })
    ),
    http.post(url, async ({ request }) => {
      sent.push(await request.json());
      return HttpResponse.json({ ID: 'task' });
    })
  );
  const toggle = vi.fn();
  const Component = withTestQueryProvider(() => (
    <HostExport
      environmentId={7}
      config={{
        Rules: [saved],
        Templates: [],
        Destinations: [],
        Version: 11,
      }}
      rule={saved}
      dirty={false}
      toggle={toggle}
      source={{
        ID: rule.SourceID,
        Name: 'shop',
        StackID: 1,
        Services: ['api', 'web'],
        Containers: [
          { ID: 'different', Name: 'web-1', Service: 'web' },
          { ID: 'selected', Name: 'api-1', Service: 'api' },
        ],
      }}
    />
  ));
  render(<Component />);
  const user = userEvent.setup();
  const start = screen.getByRole('button', {
    name: 'Start continuous export',
  });
  await waitFor(() => expect(start).toBeEnabled());
  await user.click(start);
  expect(toggle).toHaveBeenCalledWith('start');
  await user.click(screen.getByText(/Export now ·/));
  expect(screen.getByLabelText('Container')).toHaveValue('selected');
  expect(screen.queryByText('web-1')).not.toBeInTheDocument();
  expect(screen.queryByLabelText('JSON array')).toBeNull();
  expect(screen.queryAllByLabelText('Include header')).toHaveLength(
    codec === 'CSV' ? 1 : 0
  );
  await user.click(screen.getByRole('button', { name: 'Export now' }));
  await waitFor(() => expect(sent).toHaveLength(1));
  expect(sent[0]).toMatchObject({
    Header: codec === 'CSV',
    Array: false,
    ContainerID: 'selected',
    Version: 11,
  });
});

test.each([true, false])(
  'a pending environment stop prevents new starts but still allows another stop, enabled=%s',
  async (enabled) => {
    server.use(
      http.get(url, () =>
        HttpResponse.json({
          Managed: true,
          HostReady: true,
          VectorRunning: true,
          Readers: 1,
          SyncState: 'Pending',
          Live: {},
          Job: {},
        })
      )
    );
    const Component = withTestQueryProvider(() => (
      <HostExport
        environmentId={7}
        config={{ Rules: [rule], Templates: [], Destinations: [], Version: 11 }}
        rule={{ ...rule, EnabledBy: enabled ? 2 : 0 }}
        dirty={false}
        managed
        editLocked
        toggle={vi.fn()}
        source={{
          ID: rule.SourceID,
          Name: 'shop',
          StackID: 1,
          Services: ['api'],
          Containers: [],
        }}
      />
    ));
    render(<Component />);
    expect(await screen.findByText(/Delivery unknown/)).toBeInTheDocument();
    const button = screen.getByRole('button', {
      name: /continuous export/,
    }) as HTMLButtonElement;
    expect(button.disabled).toBe(!enabled);
  }
);
