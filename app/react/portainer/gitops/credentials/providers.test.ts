import { matchesRepository, validServer } from './providers';

const credential = {
  serverUrl: 'https://git.example.com',
  scopes: ['platform', 'products/website'],
};

describe('Git credential scope', () => {
  it.each([
    'https://git.example.com/platform/subgroup/api.git',
    'https://GIT.example.com:443/platform/app',
    'https://git.example.com/products/website.git/',
  ])('matches %s', (url) => {
    expect(matchesRepository(credential, url)).toBe(true);
  });

  it.each([
    'http://git.example.com/platform/app',
    'https://git.example.com:8443/platform/app',
    'https://git.example.com.other.example/platform/app',
    'https://git.example.com/platform-x/app',
    'https://git.example.com/products/website-db',
    'https://git.example.com/Platform/app',
    'https://git.example.com/platform/app?branch=main',
    'https://git.example.com/platform%2fapp',
    'https://git.example.com/path/../platform/app',
    'https://reader@git.example.com/platform/app',
    'git@git.example.com:platform/app',
    'https://git.example.com',
  ])('does not match %s', (url) => {
    expect(matchesRepository(credential, url)).toBe(false);
  });

  it('requires the matching server even with no repository restrictions', () => {
    const unrestricted = { ...credential, scopes: [] };
    expect(
      matchesRepository(unrestricted, 'https://git.example.com/other/app')
    ).toBe(true);
    expect(
      matchesRepository(unrestricted, 'https://other.example.com/other/app')
    ).toBe(false);
    expect(validServer('https://git.example.com/path')).toBe(false);
    expect(validServer('https://git.example.com:8443/')).toBe(true);
  });
});
