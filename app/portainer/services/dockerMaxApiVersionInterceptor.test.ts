import { http, HttpResponse } from 'msw';

import axios, { agentTargetHeader } from '@/portainer/services/axios/axios';
import { server } from '@/setup-tests/server';

import { MAX_DOCKER_API_VERSION } from './dockerMaxApiVersion';
import {
  resetAgentHeaders,
  setPortainerAgentTargetHeader,
} from './http-request.helper';

afterEach(resetAgentHeaders);

test('keeps Agent browse routes and target separate from Docker Engine version negotiation', async () => {
  const base = '/endpoints/59/docker';
  const version = vi.fn(() => HttpResponse.json({ ApiVersion: '1.55' }));
  const targets: (string | null)[] = [];
  server.use(
    http.get(`/api${base}/version`, version),
    http.post(`/api${base}/v2/browse/:action`, ({ request }) => {
      targets.push(request.headers.get(agentTargetHeader));
      return new HttpResponse(null, { status: 204 });
    }),
    http.get(`/api${base}/v${MAX_DOCKER_API_VERSION}/info`, ({ request }) =>
      HttpResponse.json({ node: request.headers.get(agentTargetHeader) })
    )
  );

  setPortainerAgentTargetHeader('other-node');
  await axios.post(`${base}/v2/browse/put`, undefined, {
    headers: { [agentTargetHeader]: 'selected-node' },
  });
  await axios.post(`${base}/v2/browse/mkdir`);
  expect(targets).toEqual(['selected-node', null]);
  expect(version).not.toHaveBeenCalled();

  const { data } = await axios.get(`${base}/info`);
  expect(data.node).toBe('other-node');
  expect(version).toHaveBeenCalledOnce();
});
