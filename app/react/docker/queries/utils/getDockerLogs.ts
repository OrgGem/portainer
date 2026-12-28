import _ from 'lodash';

import axios from '@/portainer/services/axios/axios';
import { isAxiosError } from '@/react/portainer/services/axios/utils/isAxiosError';

import { decodeDockerLogs } from './decodeDockerLogs';

/** Reads a log from the Docker API as plain text, one line after the other. */
export async function getDockerLogs(
  url: string,
  params: { timestamps?: boolean | number } & Record<string, unknown> = {}
) {
  try {
    // The stream is framed in bytes, so it must not be decoded as text first.
    const { data } = await axios.get<ArrayBuffer>(url, {
      params: _.pickBy(params),
      responseType: 'arraybuffer',
    });

    return decodeDockerLogs(data, !!params.timestamps);
  } catch (e) {
    if (isAxiosError(e) && e.response?.data instanceof ArrayBuffer) {
      e.response.data = parseErrorBody(e.response.data);
    }

    throw e;
  }
}

function parseErrorBody(body: ArrayBuffer) {
  const text = new TextDecoder().decode(body);

  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}
