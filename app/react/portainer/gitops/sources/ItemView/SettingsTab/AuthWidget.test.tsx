import { render, screen } from '@testing-library/react';
import { http, HttpResponse } from 'msw';

import { withTestRouter } from '@/react/test-utils/withRouter';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withUserProvider } from '@/react/test-utils/withUserProvider';
import { server } from '@/setup-tests/server';

import { SourceDetail } from '../../queries/useSource';

import { AuthWidget } from './AuthWidget';

function renderWidget(
  auth: SourceDetail['connection']['authentication'],
  admin = true
) {
  const source: SourceDetail = {
    id: 8,
    name: 'My source',
    url: 'https://github.com/org/repo.git',
    type: 'git',
    status: 'healthy',
    connection: { authentication: auth },
  };
  const UserWidget = withUserProvider(
    AuthWidget,
    admin
      ? undefined
      : {
          Id: 2,
          Role: 2,
          Username: 'user',
          UseCache: false,
          EndpointAuthorizations: [],
          ThemeSettings: { color: 'auto' },
        }
  );
  const Wrapped = withTestQueryProvider(withTestRouter(UserWidget));
  return render(<Wrapped source={source} />);
}

it('offers inline credential conversion only to administrators', () => {
  const { unmount } = renderWidget({ username: 'alice' });
  expect(screen.getByTestId('source-save-credential')).toBeVisible();
  unmount();
  renderWidget({ username: 'alice' }, false);
  expect(
    screen.queryByTestId('source-save-credential')
  ).not.toBeInTheDocument();
});

it('shows the linked account instead of offering inline conversion', async () => {
  server.use(
    http.get('/api/gitops/credentials', () =>
      HttpResponse.json([
        { id: 7, name: 'Engineering', username: 'alice', canManage: true },
      ])
    )
  );
  renderWidget({ credentialId: 7 });
  expect(
    await screen.findByTestId('source-linked-credential')
  ).toHaveTextContent('Engineering');
  expect(screen.getByTestId('source-auth-credentials')).toHaveTextContent(
    'alice'
  );
  expect(
    screen.queryByTestId('source-save-credential')
  ).not.toBeInTheDocument();
});
