import type { GitCredential } from './api';

export const providers = [
  { value: 'github', label: 'GitHub', url: 'https://github.com' },
  { value: 'gitlab', label: 'GitLab', url: 'https://gitlab.com' },
  { value: 'bitbucket', label: 'Bitbucket', url: 'https://bitbucket.org' },
  { value: 'gitea', label: 'Gitea', url: '' },
  { value: 'forgejo', label: 'Forgejo', url: '' },
  { value: 'generic', label: 'Other Git server', url: '' },
];

export function providerName(value: string) {
  return providers.find((p) => p.value === value)?.label ?? value;
}

export function repository(url: string) {
  try {
    const parsed = new URL(url);
    if (
      !/^https:\/\/[^/@?#%\\\s]+\//i.test(url) ||
      parsed.hostname.endsWith('.visualstudio.com') ||
      parsed.protocol !== 'https:' ||
      parsed.username ||
      parsed.password ||
      /[?#%\\]/.test(url) ||
      /\/\.{1,2}(?:\/|$)/.test(url)
    ) {
      return undefined;
    }
    const path = parsed.pathname
      .slice(1)
      .replace(/\/$/, '')
      .replace(/\.git$/, '');
    if (!validScope(path)) {
      return undefined;
    }
    return { origin: parsed.origin, path };
  } catch {
    return undefined;
  }
}

export function validScope(path: string) {
  return path
    .split('/')
    .every(
      (part) => /^[a-zA-Z0-9_+.-]+$/.test(part) && part !== '.' && part !== '..'
    );
}

export function validServer(url: string) {
  try {
    const parsed = new URL(url);
    return (
      parsed.protocol === 'https:' &&
      !parsed.hostname.endsWith('.visualstudio.com') &&
      !parsed.username &&
      !parsed.password &&
      /^https:\/\/[^/?#@%\\\s]+\/?$/i.test(url)
    );
  } catch {
    return false;
  }
}

export function matchesRepository(
  credential: Pick<GitCredential, 'serverUrl' | 'scopes'>,
  url: string
): boolean {
  const repo = repository(url);
  if (
    !repo ||
    !validServer(credential.serverUrl) ||
    repo.origin !== new URL(credential.serverUrl).origin
  ) {
    return false;
  }
  return (
    !credential.scopes.length ||
    credential.scopes.some((s) => {
      const scope = s.replace(/\/$/, '').replace(/\.git$/, '');
      return (
        !!scope && (repo.path === scope || repo.path.startsWith(`${scope}/`))
      );
    })
  );
}
