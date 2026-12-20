import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Formik } from 'formik';
import { http, HttpResponse } from 'msw';

import { ResourceControlOwnership } from '@/react/portainer/access-control/types';
import { withTestRouter } from '@/react/test-utils/withRouter';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withUserProvider } from '@/react/test-utils/withUserProvider';
import { server } from '@/setup-tests/server';

import { FormValues } from '../type';

import { ConfigureGit } from './ConfigureGit';

vi.mock(
  '@/react/portainer/feature-flags/feature-flags.service',
  async (importOriginal) => ({
    ...(await importOriginal<
      typeof import('@/react/portainer/feature-flags/feature-flags.service')
    >()),
    isBE: false,
  })
);

vi.mock('./ConnectionTest', () => ({
  ConnectionTest: () => null,
}));

function renderConfigureGit(polling: FormValues['git']['polling']) {
  const initialValues: FormValues = {
    name: 'test-source',
    type: 'git',
    git: {
      url: 'https://github.com/org/repo.git',
      tlsSkipVerify: false,
      connectionOk: false,
      authentication: {
        mode: 'none',
      },
      polling,
    },
    authorizedTeams: [],
    authorizedUsers: [],
    ownership: ResourceControlOwnership.ADMINISTRATORS,
  };

  const Wrapped = withTestQueryProvider(
    withTestRouter(withUserProvider(ConfigureGit))
  );
  return render(
    <Formik initialValues={initialValues} onSubmit={() => {}}>
      <Wrapped />
    </Formik>
  );
}

describe('ConfigureGit', () => {
  it('enforces TLS and clears the selected credential after a repository change', async () => {
    const user = userEvent.setup();
    server.use(
      http.get('/api/gitops/credentials', () =>
        HttpResponse.json([
          {
            id: 4,
            serverUrl: 'https://github.com',
            username: 'alice',
            name: 'Engineering',
          },
        ])
      )
    );
    renderConfigureGit({ enabled: false, interval: '' });
    const skipTLS = screen.getByRole('checkbox', {
      name: /skip tls verification/i,
    });
    await user.click(skipTLS);
    expect(skipTLS).toBeChecked();
    await user.click(screen.getByRole('radio', { name: 'Saved credential' }));
    expect(skipTLS).toBeDisabled();
    expect(skipTLS).not.toBeChecked();
    await user.click(screen.getByRole('combobox'));
    await user.click(await screen.findByText('Engineering (alice)'));
    expect(screen.getByText('Engineering (alice)')).toBeVisible();
    await user.clear(screen.getByTestId('repository-url-input'));
    expect(screen.getByText('Select a saved credential')).toBeVisible();
    await user.click(screen.getByRole('radio', { name: 'None (public)' }));
    expect(skipTLS).toBeEnabled();
  });

  it('explains that the interval only applies to regular stacks when polling is enabled', () => {
    renderConfigureGit({ enabled: true, interval: '5m' });

    expect(screen.getByText(/only applies to regular stacks/i)).toBeVisible();
  });

  it('does not show the tip when polling is disabled', () => {
    renderConfigureGit({ enabled: false, interval: '' });

    expect(
      screen.queryByText(/only applies to regular stacks/i)
    ).not.toBeInTheDocument();
  });
});
