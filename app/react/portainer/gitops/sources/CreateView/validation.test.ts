import { ResourceControlOwnership } from '@/react/portainer/access-control/types';

import { FormValues } from './type';
import { validateGitConnection, validationSchema } from './validation';

const baseAuth = {
  mode: 'none' as const,
};

const validGitValues = {
  url: 'https://github.com/org/repo.git',
  tlsSkipVerify: false,
  connectionOk: true,
  authentication: baseAuth,
  polling: { enabled: false, interval: '' },
};

describe('validateGitConnection (pick schema — no connectionOk)', () => {
  it('passes when url is valid and auth disabled', async () => {
    const schema = validateGitConnection();
    await expect(
      schema.isValid({
        url: 'https://github.com/org/repo.git',
        tlsSkipVerify: false,
        authentication: baseAuth,
      })
    ).resolves.toBe(true);
  });

  it('does not require connectionOk', async () => {
    const schema = validateGitConnection();
    await expect(
      schema.isValid({
        url: 'https://github.com/org/repo.git',
        authentication: baseAuth,
      })
    ).resolves.toBe(true);
  });

  it('rejects empty URL', async () => {
    const schema = validateGitConnection();
    await expect(
      schema.isValid({
        url: '',
        authentication: baseAuth,
      })
    ).resolves.toBe(false);
  });

  it('rejects localhost URL', async () => {
    const schema = validateGitConnection();
    await expect(
      schema.isValid({
        url: 'http://localhost/repo.git',
        authentication: baseAuth,
      })
    ).resolves.toBe(false);
  });

  it('accepts a normal https URL', async () => {
    const schema = validateGitConnection();
    await expect(
      schema.isValid({
        url: 'https://gitlab.example.com/org/repo.git',
        authentication: baseAuth,
      })
    ).resolves.toBe(true);
  });
});

describe('validationSchema git.authentication', () => {
  it('requires username and password in manual mode', async () => {
    const schema = validationSchema();
    const result = await schema.isValid({
      name: 'src',
      type: 'git',
      git: {
        ...validGitValues,
        authentication: { ...baseAuth, mode: 'manual' },
      },
      authorizedTeams: [],
      authorizedUsers: [],
      ownership: ResourceControlOwnership.ADMINISTRATORS,
    } satisfies FormValues);
    expect(result).toBe(false);
  });

  it('passes in public mode and no credentials provided', async () => {
    const schema = validationSchema();
    const result = await schema.isValid({
      name: 'src',
      type: 'git',
      git: validGitValues,
      authorizedTeams: [],
      authorizedUsers: [],
      ownership: ResourceControlOwnership.ADMINISTRATORS,
    } satisfies FormValues);
    expect(result).toBe(true);
  });

  it('passes in manual mode and credentials are provided', async () => {
    const schema = validationSchema();
    const result = await schema.isValid({
      name: 'src',
      type: 'git',
      git: {
        ...validGitValues,
        authentication: {
          ...baseAuth,
          mode: 'manual',
          username: 'alice',
          password: 'secret',
        },
      },
      authorizedTeams: [],
      authorizedUsers: [],
      ownership: ResourceControlOwnership.ADMINISTRATORS,
    } satisfies FormValues);
    expect(result).toBe(true);
  });
});

describe('validationSchema git.polling', () => {
  it('fails when polling is enabled without an interval', async () => {
    const schema = validationSchema();
    const result = await schema.isValid({
      name: 'src',
      type: 'git',
      git: {
        ...validGitValues,
        polling: { enabled: true, interval: '' },
      },
      authorizedTeams: [],
      authorizedUsers: [],
      ownership: ResourceControlOwnership.ADMINISTRATORS,
    } satisfies FormValues);
    expect(result).toBe(false);
  });

  it('fails when the interval is below the 1 minute minimum', async () => {
    const schema = validationSchema();
    const result = await schema.isValid({
      name: 'src',
      type: 'git',
      git: {
        ...validGitValues,
        polling: { enabled: true, interval: '30s' },
      },
      authorizedTeams: [],
      authorizedUsers: [],
      ownership: ResourceControlOwnership.ADMINISTRATORS,
    } satisfies FormValues);
    expect(result).toBe(false);
  });

  it('passes when polling is enabled with a valid interval', async () => {
    const schema = validationSchema();
    const result = await schema.isValid({
      name: 'src',
      type: 'git',
      git: {
        ...validGitValues,
        polling: { enabled: true, interval: '5m' },
      },
      authorizedTeams: [],
      authorizedUsers: [],
      ownership: ResourceControlOwnership.ADMINISTRATORS,
    } satisfies FormValues);
    expect(result).toBe(true);
  });

  it('passes when polling is disabled regardless of interval', async () => {
    const schema = validationSchema();
    const result = await schema.isValid({
      name: 'src',
      type: 'git',
      git: {
        ...validGitValues,
        polling: { enabled: false, interval: '' },
      },
      authorizedTeams: [],
      authorizedUsers: [],
      ownership: ResourceControlOwnership.ADMINISTRATORS,
    } satisfies FormValues);
    expect(result).toBe(true);
  });

  it('passes when polling is disabled and interval is undefined, as Formik casts an empty string to undefined before validating', async () => {
    const schema = validationSchema();
    const result = await schema.isValid({
      name: 'src',
      type: 'git',
      git: {
        ...validGitValues,
        polling: { enabled: false, interval: undefined },
      },
      authorizedTeams: [],
      authorizedUsers: [],
      ownership: ResourceControlOwnership.ADMINISTRATORS,
    });
    expect(result).toBe(true);
  });
});

describe('validationSchema full git (requires connectionOk)', () => {
  it('fails when connectionOk is false', async () => {
    const schema = validationSchema();
    const result = await schema.isValid({
      name: 'src',
      type: 'git',
      git: {
        ...validGitValues,
        connectionOk: false,
      },
      authorizedTeams: [],
      authorizedUsers: [],
      ownership: ResourceControlOwnership.ADMINISTRATORS,
    } satisfies FormValues);
    expect(result).toBe(false);
  });

  it('passes when connectionOk is true', async () => {
    const schema = validationSchema();
    const result = await schema.isValid({
      name: 'src',
      type: 'git',
      git: validGitValues,
      authorizedTeams: [],
      authorizedUsers: [],
      ownership: ResourceControlOwnership.ADMINISTRATORS,
    } satisfies FormValues);
    expect(result).toBe(true);
  });

  it('requires name', async () => {
    const schema = validationSchema();
    const result = await schema.isValid({
      name: '',
      type: 'git',
      git: validGitValues,
      authorizedTeams: [],
      authorizedUsers: [],
      ownership: ResourceControlOwnership.ADMINISTRATORS,
    } satisfies FormValues);
    expect(result).toBe(false);
  });
});

describe('saved credentials', () => {
  const git = {
    ...validGitValues,
    authentication: { mode: 'saved', credentialId: 7 },
  };

  it('does not require manual fields for a saved credential', async () => {
    expect(await validateGitConnection().isValid(git)).toBe(true);
  });

  it('requires TLS verification when using a saved credential', async () => {
    expect(
      await validateGitConnection().isValid({ ...git, tlsSkipVerify: true })
    ).toBe(false);
  });

  it.each([undefined, 0, -1, 1.2])(
    'rejects invalid ID %s',
    async (credentialId) => {
      expect(
        await validateGitConnection().isValid({
          ...git,
          authentication: { mode: 'saved', credentialId },
        })
      ).toBe(false);
    }
  );

  it.each([
    'http://github.com/org/repo',
    'https://user@github.com/org/repo',
    'https://github.com/org/repo?ref=main',
  ])('rejects unsupported URL %s', async (url) => {
    expect(await validateGitConnection().isValid({ ...git, url })).toBe(false);
  });
});
