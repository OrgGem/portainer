import { describe, it, expect, vi, beforeEach } from 'vitest';

import { getReturnUrl } from '@/react/portainer/helpers/returnUrl';

import AuthenticationController from './authController.js';

const AUTH_URL = 'http://localhost:9000/#!/auth';

vi.mock('angular', () => {
  const module = { controller: vi.fn() };
  return { default: { module: vi.fn(() => module) }, module: vi.fn(() => module) };
});

vi.mock('@/react/portainer/helpers/returnUrl', () => ({
  getReturnUrl: vi.fn(),
  cleanReturnUrl: vi.fn(),
  storeReturnUrl: vi.fn(),
}));

vi.mock('@/react/portainer/environments/environment.service', () => ({
  getEnvironments: vi.fn(() => Promise.resolve({ value: [{ Id: 1 }] })),
}));

vi.mock('@/portainer/services/http-request.helper', () => ({
  dispatchCacheRefreshEvent: vi.fn(),
}));

function buildController({
  userDetails = {},
  isAdmin = false,
  routes = {},
  publicSettings = {},
  stateParams = {},
  isAuthenticated = false,
  logoutReason = '',
} = {}) {
  const $state = { go: vi.fn(), current: { name: 'portainer.auth' } };
  const $window = { location: { href: AUTH_URL, search: '' } };
  // stands in for ui-router: unknown paths fall to the `otherwise` rule (type RAW)
  const $urlService = {
    match: ({ path }) => (routes[path] ? { rule: { type: 'STATE', state: { name: routes[path] } } } : { rule: { type: 'RAW' } }),
    url: vi.fn(),
    sync: vi.fn(),
  };

  const controller = new AuthenticationController(
    vi.fn(),
    {},
    $state,
    stateParams,
    $window,
    $urlService,
    {
      getUserDetails: () => ({ ID: 7, ...userDetails }),
      isAdmin: () => isAdmin,
      isAuthenticated: () => isAuthenticated,
    },
    { administratorExists: vi.fn(() => Promise.resolve(true)) },
    { initialize: vi.fn(), getState: () => ({ application: { logo: '' } }) },
    { error: vi.fn() },
    { publicSettings: vi.fn(() => Promise.resolve(publicSettings)) },
    { getParameter: vi.fn(() => null) },
    {
      storeLoginStateUUID: vi.fn(),
      getLogoutReason: vi.fn(() => logoutReason),
      cleanLogoutReason: vi.fn(),
    },
    {}
  );

  return { controller, $state, $window, $urlService };
}

beforeEach(() => {
  vi.clearAllMocks();
  getReturnUrl.mockReturnValue(null);
});

describe('postLoginSteps', () => {
  it('goes home when there is no returnUrl', async () => {
    const { controller, $state, $window } = buildController();

    await controller.postLoginSteps();

    expect($state.go).toHaveBeenCalledWith('portainer.home');
    expect($window.location.href).toBe(AUTH_URL);
  });

  it('follows a cross-document returnUrl', async () => {
    getReturnUrl.mockReturnValue('/addons/portainer-run/services');
    const { controller, $state, $window } = buildController();

    await controller.postLoginSteps();

    expect($window.location.href).toBe('/addons/portainer-run/services');
    expect($state.go).not.toHaveBeenCalled();
  });

  it('ignores an off-origin returnUrl', async () => {
    getReturnUrl.mockReturnValue('https://evil.example.com/steal');
    const { controller, $state, $window } = buildController();

    await controller.postLoginSteps();

    expect($state.go).toHaveBeenCalledWith('portainer.home');
    expect($window.location.href).toBe(AUTH_URL);
  });

  it('ignores a returnUrl that points at the API', async () => {
    getReturnUrl.mockReturnValue('/api/endpoints/1/kubernetes/api/v1/namespaces/default/services/http:web:80/proxy/');
    const { controller, $state, $window } = buildController();

    await controller.postLoginSteps();

    expect($state.go).toHaveBeenCalledWith('portainer.home');
    expect($window.location.href).toBe(AUTH_URL);
  });

  it('routes a same-document returnUrl through ui-router instead of location.href', async () => {
    getReturnUrl.mockReturnValue('#!/docker/dashboard');
    const { controller, $state, $window, $urlService } = buildController({
      routes: { '/docker/dashboard': 'docker.dashboard' },
    });

    await controller.postLoginSteps();

    expect($urlService.url).toHaveBeenCalledWith('/docker/dashboard');
    expect($urlService.sync).toHaveBeenCalled();
    expect($window.location.href).toBe(AUTH_URL);
    expect($state.go).not.toHaveBeenCalled();
  });

  it('falls back to the normal destination when the returnUrl matches no state', async () => {
    getReturnUrl.mockReturnValue('#!/does-not-exist');
    const { controller, $state, $window, $urlService } = buildController();

    await controller.postLoginSteps();

    expect($state.go).toHaveBeenCalledWith('portainer.home');
    expect($urlService.url).not.toHaveBeenCalled();
    expect($window.location.href).toBe(AUTH_URL);
  });

  it('falls back to the normal destination for a self-referential returnUrl', async () => {
    getReturnUrl.mockReturnValue('#!/auth');
    const { controller, $state, $urlService } = buildController({ routes: { '/auth': 'portainer.auth' } });

    await controller.postLoginSteps();

    expect($state.go).toHaveBeenCalledWith('portainer.home');
    expect($urlService.url).not.toHaveBeenCalled();
  });

  it('does not follow a returnUrl over a forced password change', async () => {
    getReturnUrl.mockReturnValue('/addons/portainer-run/services');
    const { controller, $state, $window } = buildController({ userDetails: { forceChangePassword: true } });

    await controller.postLoginSteps();

    expect($state.go).toHaveBeenCalledWith('portainer.account');
    expect($window.location.href).toBe(AUTH_URL);
  });

  it('does not follow a returnUrl over the wizard when an admin has no environments', async () => {
    const { getEnvironments } = await import('@/react/portainer/environments/environment.service');
    getEnvironments.mockResolvedValueOnce({ value: [] });
    getReturnUrl.mockReturnValue('/addons/portainer-run/services');
    const { controller, $state, $window } = buildController({ isAdmin: true });

    await controller.postLoginSteps();

    expect($state.go).toHaveBeenCalledWith('portainer.wizard');
    expect($window.location.href).toBe(AUTH_URL);
  });
});

describe('OAuthHideInternalAuth', () => {
  it('redirects automatically to OAuthLoginURI when OAuth and OAuthHideInternalAuth are enabled', async () => {
    const { controller, $window } = buildController({
      publicSettings: {
        AuthenticationMethod: 3,
        OAuthLoginURI: 'https://idp.example.com/oauth/authorize?client_id=abc',
        OAuthHideInternalAuth: true,
      },
    });

    await controller.onInit();

    expect(controller.state.OAuthHideInternalAuth).toBe(true);
    expect(controller.state.showStandardLogin).toBe(false);
    expect($window.location.href).toMatch(/^https:\/\/idp\.example\.com\/oauth\/authorize\?client_id=abc&state=/);
  });

  it('does not auto-redirect when reload param is set (after logout) and blocks toggling internal login', async () => {
    const { controller, $window } = buildController({
      stateParams: { reload: true },
      publicSettings: {
        AuthenticationMethod: 3,
        OAuthLoginURI: 'https://idp.example.com/oauth/authorize?client_id=abc',
        OAuthHideInternalAuth: true,
      },
    });

    await controller.onInit();

    expect($window.location.href).toBe(AUTH_URL);
    expect(controller.state.loginInProgress).toBe(false);
    controller.toggleStandardLogin();
    expect(controller.state.showStandardLogin).toBe(false);
  });

  it('does not auto-redirect when there is an authentication error', async () => {
    const { controller, $window } = buildController({
      logoutReason: 'Session expired',
      publicSettings: {
        AuthenticationMethod: 3,
        OAuthLoginURI: 'https://idp.example.com/oauth/authorize?client_id=abc',
        OAuthHideInternalAuth: true,
      },
    });

    await controller.onInit();

    expect($window.location.href).toBe(AUTH_URL);
    expect(controller.state.AuthenticationError).toBe('Session expired');
    expect(controller.state.loginInProgress).toBe(false);
  });
});

describe('onInit with OAuth and the password form hidden', () => {
  const publicSettings = { AuthenticationMethod: 3, OAuthHideInternalAuth: true, OAuthLoginURI: 'https://idp.test/authorize?client_id=x' };

  it('redirects to the identity provider', async () => {
    const { controller, $window } = buildController({ publicSettings });

    await controller.onInit();

    expect($window.location.href).toContain('https://idp.test/authorize');
  });

  it('keeps password login on the internal-auth route', async () => {
    const { controller, $state, $window } = buildController({ publicSettings });
    $state.current.name = 'portainer.internal-auth';

    await controller.onInit();

    expect(controller.state.showStandardLogin).toBe(true);
    expect(controller.state.showOAuthLogin).toBe(false);
    expect($window.location.href).toBe(AUTH_URL);
  });

  it('does not loop when the identity provider returns an error', async () => {
    const { controller, $window } = buildController({ publicSettings });
    controller.URLHelper.getParameter = (name) => (name === 'error' ? 'access_denied' : null);

    await controller.onInit();

    expect(controller.state.AuthenticationError).toBe('OAuth sign-in failed');
    expect($window.location.href).toBe(AUTH_URL);
  });
});
