import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { HttpResponse } from 'msw';

import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { server, http } from '@/setup-tests/server';

import { AssignmentForm } from './Assignment';
import { CredentialForm } from './CredentialForm';
import { Candidate, GitCredential } from './api';

vi.mock('@/portainer/services/notifications', () => ({
  notifySuccess: vi.fn(),
}));
vi.mock('@uirouter/react', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@uirouter/react')>()),
  useRouter: () => ({ stateService: { go: vi.fn() } }),
}));
vi.mock('@@/Link', () => ({ Link: () => null }));
vi.mock('@/react/portainer/access-control/EditDetails/useLoadState', () => ({
  useLoadState: () => ({
    users: [{ Id: 5, Username: 'reader-alice' }],
    teams: [{ Id: 7, Name: 'App operators' }],
    isLoading: false,
  }),
}));

const source: Candidate = {
  id: 3,
  name: 'Payments',
  url: 'https://git.example.com/platform/payments.git',
  username: 'reader',
  hasInline: true,
  credentialId: 0,
};

const credential: GitCredential = {
  id: 1,
  name: 'Platform',
  version: 2,
  provider: 'gitlab',
  serverUrl: 'https://git.example.com',
  username: 'reader',
  scopes: ['platform'],
  expiresAt: '',
  status: 'healthy',
  canManage: true,
  userAccesses: [5],
  teamAccesses: [7],
  history: [],
  sources: [source],
  workflows: [],
};

describe('Git credentials', () => {
  it('converts an existing source without asking the browser for the saved token', async () => {
    const user = userEvent.setup();
    const posted = vi.fn();
    server.use(
      http.post('/api/gitops/credentials', async ({ request }) => {
        posted(await request.json());
        return HttpResponse.json({});
      })
    );
    const Form = withTestQueryProvider(() => (
      <CredentialForm source={source} />
    ));
    render(<Form />);
    expect(screen.queryByLabelText(/access token/i)).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Create credential' }));
    await waitFor(() => expect(posted).toHaveBeenCalledTimes(1));
    expect(posted.mock.calls[0][0]).toMatchObject({
      sourceId: 3,
      serverUrl: 'https://git.example.com',
      scopes: ['platform/payments'],
    });
    expect(posted.mock.calls[0][0]).not.toHaveProperty('token');
  });

  it('protects linked credentials and preserves access when rotating a token', async () => {
    const user = userEvent.setup();
    const put = vi.fn();
    server.use(
      http.put('/api/gitops/credentials/1', async ({ request }) => {
        put(await request.json());
        return HttpResponse.json({});
      })
    );
    const Form = withTestQueryProvider(() => (
      <CredentialForm credential={credential} />
    ));
    render(<Form />);
    expect(
      screen.getByRole('button', { name: 'Delete credential' })
    ).toBeDisabled();
    const token = screen.getByLabelText('New access token');
    expect(token).toHaveValue('');
    expect(token).toHaveAttribute('type', 'password');
    await user.type(token, 'test-only');
    await user.click(screen.getByRole('button', { name: 'Rotate token' }));
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        expect.objectContaining({
          version: 2,
          token: 'test-only',
          userAccesses: [5],
          teamAccesses: [7],
        })
      )
    );
    expect(put.mock.calls[0][0]).not.toHaveProperty('history');
  });

  it('tests the stored credential without sending a replacement token and clears stale results', async () => {
    const user = userEvent.setup();
    const requestBody = vi.fn();
    server.use(
      http.post('/api/gitops/credentials/test', async ({ request }) => {
        requestBody(await request.json());
        return HttpResponse.json({
          success: true,
          results: [{ sourceId: 3, url: source.url, success: true }],
        });
      })
    );
    const Form = withTestQueryProvider(() => (
      <CredentialForm credential={credential} />
    ));
    render(<Form />);
    expect(screen.getByText('reader-alice')).toBeVisible();
    expect(screen.getByText('App operators')).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Test connection' }));
    expect(await screen.findByText('Connection test passed')).toBeVisible();
    expect(requestBody.mock.calls[0][0]).toMatchObject({
      id: 1,
      version: 2,
      repoUrl: '',
    });
    expect(requestBody.mock.calls[0][0]).not.toHaveProperty('token');
    await user.type(screen.getByLabelText('Repository scope'), 'other');
    expect(
      screen.queryByText('Connection test passed')
    ).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled();
  });

  it('leaves apply disabled after a failed preview', async () => {
    const user = userEvent.setup();
    server.use(
      http.post('/api/gitops/credentials/1/assign', () =>
        HttpResponse.json({
          success: false,
          results: [
            {
              sourceId: 3,
              url: source.url,
              success: false,
              error: 'Git read check failed.',
            },
          ],
        })
      )
    );
    const Form = withTestQueryProvider(() => (
      <AssignmentForm credential={credential} candidates={[source]} />
    ));
    render(<Form />);
    await user.click(screen.getByLabelText('Payments'));
    await user.click(
      screen.getByRole('button', { name: 'Preview assignment' })
    );
    expect(await screen.findByText('Git read check failed.')).toBeVisible();
    expect(
      screen.getByRole('button', { name: 'Apply assignment' })
    ).toBeDisabled();
  });

  it('requires a successful preview for the current assignment selection', async () => {
    const user = userEvent.setup();
    const posted = vi.fn();
    server.use(
      http.post('/api/gitops/credentials/1/assign', async ({ request }) => {
        posted(await request.json());
        return HttpResponse.json({ success: true, results: [] });
      })
    );
    const Form = withTestQueryProvider(() => (
      <AssignmentForm
        credential={credential}
        candidates={[source, { ...source, id: 4, name: 'Reporting' }]}
      />
    ));
    render(<Form />);
    const apply = screen.getByRole('button', { name: 'Apply assignment' });
    const preview = screen.getByRole('button', { name: 'Preview assignment' });
    await user.click(screen.getByLabelText('Payments'));
    expect(apply).toBeDisabled();
    await user.click(preview);
    await waitFor(() => expect(apply).toBeEnabled());
    expect(posted).toHaveBeenCalledWith({
      sourceIds: [3],
      version: 2,
      dryRun: true,
    });
    await user.click(screen.getByLabelText('Reporting'));
    expect(apply).toBeDisabled();
    await user.click(preview);
    await waitFor(() => expect(apply).toBeEnabled());
    await user.click(apply);
    await waitFor(() =>
      expect(posted).toHaveBeenCalledWith({
        sourceIds: [3, 4],
        version: 2,
        dryRun: false,
      })
    );
    await waitFor(() => expect(apply).toBeDisabled());
  });

  it('syncs credential version when untouched and recovers cleanly from 409 conflicts when dirty', async () => {
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      const user = userEvent.setup();
      const put = vi.fn();
      let attempt = 0;
      server.use(
        http.put('/api/gitops/credentials/1', async ({ request }) => {
          put(await request.json());
          attempt += 1;
          if (attempt === 1) {
            return HttpResponse.json(
              {
                message:
                  'credential or source changed, refresh and try again',
              },
              { status: 409 }
            );
          }
          return HttpResponse.json({ id: 1, version: 4 });
        }),
        http.get('/api/gitops/credentials', () =>
          HttpResponse.json([
            { ...credential, version: 3, name: 'Platform v3' },
          ])
        )
      );

      const Wrapper = withTestQueryProvider(
        ({ item }: { item: GitCredential }) => (
          <CredentialForm credential={item} />
        )
      );
      const { rerender } = render(<Wrapper item={credential} />);

      // Untouched form automatically syncs to the newer version.
      rerender(
        <Wrapper item={{ ...credential, version: 3, name: 'Platform v3' }} />
      );
      expect(screen.getByLabelText(/^Name/i)).toHaveValue('Platform v3');

      // Dirty form shows conflict warning on 409 and allows reloading the latest version.
      const nameInput = screen.getByLabelText(/^Name/i);
      await user.clear(nameInput);
      await user.type(nameInput, 'Local edit');
      await user.click(screen.getByRole('button', { name: 'Save changes' }));

      expect(
        await screen.findByText(/Credential updated elsewhere/i)
      ).toBeVisible();
      expect(put.mock.calls[0][0]).toMatchObject({ version: 3 });

      // Server advances to version 4; reload latest resets form and submits version 4.
      rerender(
        <Wrapper item={{ ...credential, version: 4, name: 'Platform v4' }} />
      );
      await user.click(screen.getByRole('button', { name: 'Reload latest' }));
      expect(screen.getByLabelText(/^Name/i)).toHaveValue('Platform v4');
      await user.click(screen.getByRole('button', { name: 'Save changes' }));
      await waitFor(() => expect(put).toHaveBeenCalledTimes(2));
      expect(put.mock.calls[1][0]).toMatchObject({
        version: 4,
        name: 'Platform v4',
      });
    } finally {
      errSpy.mockRestore();
    }
  });

  it('does not require .git when testing a repository URL', async () => {
    const user = userEvent.setup();
    const requestBody = vi.fn();
    server.use(
      http.post('/api/gitops/credentials/test', async ({ request }) => {
        requestBody(await request.json());
        return HttpResponse.json({
          success: true,
          results: [
            {
              sourceId: 0,
              url: 'https://git.example.com/platform/payments',
              success: true,
            },
          ],
        });
      })
    );
    const Form = withTestQueryProvider(() => (
      <CredentialForm credential={credential} />
    ));
    render(<Form />);
    const input = screen.getByLabelText('Repository URL');
    expect(input).toHaveAttribute(
      'placeholder',
      'https://git.example.com/group/repo'
    );
    await user.type(input, 'https://git.example.com/platform/payments');
    await user.click(screen.getByRole('button', { name: 'Test connection' }));
    expect(await screen.findByText('Connection test passed')).toBeVisible();
    expect(requestBody.mock.calls[0][0]).toMatchObject({
      id: 1,
      version: 2,
      repoUrl: 'https://git.example.com/platform/payments',
    });
  });

  it('does not disable saving when only the optional test repository URL is invalid', async () => {
    const user = userEvent.setup();
    const Form = withTestQueryProvider(() => (
      <CredentialForm credential={credential} />
    ));
    render(<Form />);
    await user.type(
      screen.getByLabelText('Repository URL'),
      'https://other.example.com/nope/repo'
    );
    expect(
      screen.getByRole('button', { name: 'Test connection' })
    ).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled();
  });

  it('keeps assignment usable when a previously selected candidate disappears on refetch', async () => {
    const user = userEvent.setup();
    const posted = vi.fn();
    server.use(
      http.post('/api/gitops/credentials/1/assign', async ({ request }) => {
        posted(await request.json());
        return HttpResponse.json({ success: true, results: [] });
      })
    );
    const second: Candidate = { ...source, id: 4, name: 'Reporting' };
    const Wrapper = withTestQueryProvider(
      ({ items }: { items: Candidate[] }) => (
        <AssignmentForm credential={credential} candidates={items} />
      )
    );
    const { rerender } = render(<Wrapper items={[source, second]} />);

    await user.click(screen.getByLabelText('Payments'));
    await user.click(screen.getByLabelText('Reporting'));
    await user.click(
      screen.getByRole('button', { name: 'Preview assignment' })
    );
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Apply assignment' })
      ).toBeEnabled()
    );

    // Candidate 4 disappears after background refresh.
    rerender(<Wrapper items={[source]} />);
    expect(
      screen.getByRole('button', { name: 'Apply assignment' })
    ).toBeDisabled();
    expect(
      screen.getByRole('button', { name: 'Preview assignment' })
    ).toBeEnabled();
    await user.click(
      screen.getByRole('button', { name: 'Preview assignment' })
    );
    await waitFor(() =>
      expect(posted).toHaveBeenLastCalledWith({
        sourceIds: [3],
        version: 2,
        dryRun: true,
      })
    );
  });
});
