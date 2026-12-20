import { buildUpdatePayload } from './payload';
import { SettingsFormValues } from './types';

const baseValues: SettingsFormValues = {
  name: 'my-source',
  url: 'https://github.com/org/repo.git',
  tlsSkipVerify: false,
  mode: 'none',
  username: '',
  password: '',
  pollingEnabled: false,
  interval: '',
};

describe('buildUpdatePayload interval handling', () => {
  it('omits interval when polling settings are unchanged', () => {
    const payload = buildUpdatePayload(baseValues, baseValues);
    expect(payload.interval).toBeUndefined();
  });

  it('sends the interval when polling is newly enabled', () => {
    const values: SettingsFormValues = {
      ...baseValues,
      pollingEnabled: true,
      interval: '5m',
    };
    const payload = buildUpdatePayload(values, baseValues);
    expect(payload.interval).toBe('5m');
  });

  it('sends an empty interval when polling is disabled', () => {
    const initialValues: SettingsFormValues = {
      ...baseValues,
      pollingEnabled: true,
      interval: '5m',
    };
    const values: SettingsFormValues = {
      ...initialValues,
      pollingEnabled: false,
    };
    const payload = buildUpdatePayload(values, initialValues);
    expect(payload.interval).toBe('');
  });

  it('sends the updated interval when the value changes while enabled', () => {
    const initialValues: SettingsFormValues = {
      ...baseValues,
      pollingEnabled: true,
      interval: '5m',
    };
    const values: SettingsFormValues = { ...initialValues, interval: '10m' };
    const payload = buildUpdatePayload(values, initialValues);
    expect(payload.interval).toBe('10m');
  });
});

describe('buildUpdatePayload authentication', () => {
  const saved: SettingsFormValues = {
    ...baseValues,
    mode: 'saved',
    credentialId: 4,
  };
  const manual: SettingsFormValues = {
    ...baseValues,
    mode: 'manual',
    username: 'alice',
    password: 'new-value',
  };

  it('links a credential without submitting inline values', () => {
    const payload = buildUpdatePayload(
      { ...manual, mode: 'saved', credentialId: 4 },
      manual
    );
    expect(payload).toEqual({ credentialId: 4 });
  });

  it('retains a linked credential when only metadata changed', () => {
    expect(buildUpdatePayload({ ...saved, name: 'new name' }, saved)).toEqual({
      name: 'new name',
    });
  });

  it('switches saved credentials without clearing authentication', () => {
    expect(buildUpdatePayload({ ...saved, credentialId: 5 }, saved)).toEqual({
      credentialId: 5,
    });
  });

  it('sets both manual fields when replacing a saved credential', () => {
    expect(buildUpdatePayload(manual, { ...saved, username: 'alice' })).toEqual(
      {
        authentication: { username: 'alice', password: 'new-value' },
      }
    );
  });

  it.each([saved, manual])(
    'explicitly clears $mode authentication',
    (initial) => {
      expect(buildUpdatePayload(baseValues, initial)).toEqual({
        clearAuthentication: true,
      });
    }
  );
});
