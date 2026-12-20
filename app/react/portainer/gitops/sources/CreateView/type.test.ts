import {
  AccessControlFormData,
  ResourceControlOwnership,
} from '@/react/portainer/access-control/types';

import { formValuesToCreatePayload, gitFormValuesToTestPayload } from './type';

const baseGit = {
  url: 'https://github.com/org/repo.git',
  tlsSkipVerify: false,
  polling: { enabled: false, interval: '' },
  connectionOk: false,
};

const baseUAC: AccessControlFormData = {
  authorizedTeams: [],
  authorizedUsers: [],
  ownership: ResourceControlOwnership.ADMINISTRATORS,
};

describe('formValuesToCreatePayload', () => {
  it('populates authentication in manual mode with username and password', () => {
    const payload = formValuesToCreatePayload({
      ...baseUAC,
      name: 'my-source',
      type: 'git',
      git: {
        ...baseGit,
        authentication: {
          mode: 'manual',
          username: 'alice',
          password: 'secret',
        },
      },
    });

    expect(payload.git.authentication).toEqual({
      username: 'alice',
      password: 'secret',
    });
  });

  it('omits authentication in public mode', () => {
    const payload = formValuesToCreatePayload({
      ...baseUAC,
      name: 'my-source',
      type: 'git',
      git: {
        ...baseGit,
        authentication: { mode: 'none' },
      },
    });

    expect(payload.git.authentication).toBeUndefined();
  });

  it('omits authentication in manual mode but username is missing', () => {
    const payload = formValuesToCreatePayload({
      ...baseUAC,
      name: 'my-source',
      type: 'git',
      git: {
        ...baseGit,
        authentication: {
          mode: 'manual',
          password: 'secret',
        },
      },
    });

    expect(payload.git.authentication).toBeUndefined();
  });

  it('omits authentication in manual mode but password is missing', () => {
    const payload = formValuesToCreatePayload({
      ...baseUAC,
      name: 'my-source',
      type: 'git',
      git: {
        ...baseGit,
        authentication: {
          mode: 'manual',
          username: 'alice',
        },
      },
    });

    expect(payload.git.authentication).toBeUndefined();
  });

  it('sends the interval when polling is enabled', () => {
    const payload = formValuesToCreatePayload({
      ...baseUAC,
      name: 'my-source',
      type: 'git',
      git: {
        ...baseGit,
        authentication: { mode: 'none' },
        polling: { enabled: true, interval: '5m' },
      },
    });

    expect(payload.git.interval).toBe('5m');
  });

  it('sends an empty interval when polling is disabled', () => {
    const payload = formValuesToCreatePayload({
      ...baseUAC,
      name: 'my-source',
      type: 'git',
      git: {
        ...baseGit,
        authentication: { mode: 'none' },
        polling: { enabled: false, interval: '5m' },
      },
    });

    expect(payload.git.interval).toBe('');
  });

  it('does not include connectionOk in the create payload', () => {
    const payload = formValuesToCreatePayload({
      ...baseUAC,
      name: 'my-source',
      type: 'git',
      git: {
        ...baseGit,
        connectionOk: true,
        authentication: { mode: 'none' },
      },
    });

    expect(payload.git).not.toHaveProperty('connectionOk');
  });
});

describe('gitFormValuesToTestPayload', () => {
  it('populates authentication in manual mode with username and password', () => {
    const payload = gitFormValuesToTestPayload({
      ...baseGit,
      authentication: {
        mode: 'manual',
        username: 'alice',
        password: 'secret',
      },
    });

    expect(payload.authentication).toEqual({
      username: 'alice',
      password: 'secret',
    });
  });

  it('omits authentication in public mode', () => {
    const payload = gitFormValuesToTestPayload({
      ...baseGit,
      authentication: { mode: 'none' },
    });

    expect(payload.authentication).toBeUndefined();
  });
});

it('uses the same ID and omits manual fields for create and test', () => {
  const git = {
    ...baseGit,
    authentication: {
      mode: 'saved' as const,
      credentialId: 7,
      username: 'old-name',
      password: 'old-value',
    },
  };

  const create = formValuesToCreatePayload({
    ...baseUAC,
    name: 'my-source',
    type: 'git',
    git,
  });

  for (const payload of [create.git, gitFormValuesToTestPayload(git)]) {
    expect(payload.credentialId).toBe(7);
    expect(payload.authentication).toBeUndefined();
  }
});
