import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';

import { withTestRouter } from '@/react/test-utils/withRouter';
import { withTestQueryProvider } from '@/react/test-utils/withTestQuery';
import { withUserProvider } from '@/react/test-utils/withUserProvider';
import { server } from '@/setup-tests/server';

import { AuthenticationValues } from './authentication';
import { GitAuthentication } from './GitAuthentication';

const credential = {
  id: 7,
  serverUrl: 'https://github.com',
  username: 'alice',
  name: 'Engineering',
  scopes: ['org'],
};

function renderPicker(values: AuthenticationValues) {
  server.use(
    http.get('/api/gitops/credentials', () =>
      HttpResponse.json([
        credential,
        {
          ...credential,
          id: 8,
          name: 'Wrong server',
          serverUrl: 'https://gitlab.com',
        },
        { ...credential, id: 9, name: 'Wrong scope', scopes: ['other'] },
        { ...credential, id: 10, name: 'Legacy', status: 'expired' },
      ])
    )
  );
  const onChange = vi.fn();
  const Wrapped = withTestQueryProvider(
    withTestRouter(withUserProvider(GitAuthentication))
  );
  render(
    <Wrapped
      values={values}
      onChange={onChange}
      url="https://github.com/org/repo.git"
    />
  );
  return onChange;
}

it('clears a manual token on switching to a saved credential', async () => {
  const user = userEvent.setup();
  const onChange = renderPicker({
    mode: 'manual',
    username: 'alice',
    password: 'old-token',
  });
  await user.click(screen.getByRole('radio', { name: 'Saved credential' }));
  expect(onChange).toHaveBeenCalledWith({
    mode: 'saved',
    username: '',
    password: '',
    credentialId: undefined,
  });
});

it('restricts choices to matching, unexpired credentials and selects by ID', async () => {
  const user = userEvent.setup();
  const onChange = renderPicker({ mode: 'saved' });
  expect(
    screen.queryByLabelText(/Personal Access Token/i)
  ).not.toBeInTheDocument();
  expect(screen.getByTestId('add-source-credential')).toHaveAttribute(
    'target',
    '_blank'
  );
  await user.click(screen.getByRole('combobox'));
  const available = await screen.findByText('Engineering (alice)');
  expect(screen.queryByText(/Wrong/)).not.toBeInTheDocument();
  await user.click(screen.getByText(/Legacy .*expired/));
  expect(onChange).not.toHaveBeenCalled();
  await user.click(available);
  expect(onChange).toHaveBeenCalledWith({ credentialId: 7 });
});

it('keeps an existing source reference visible without permission to reuse it', async () => {
  renderPicker({ mode: 'saved', credentialId: 11 });
  expect(await screen.findByText('Current credential #11')).toBeVisible();
});
