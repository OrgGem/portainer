import axios from '@/portainer/services/axios/axios';

import type { Diagram, DiagramBody } from './diagram';
import { maxDiagramBytes } from './diagramValidation';

type Summary = Omit<Diagram, 'body'> & {
  body: Pick<DiagramBody, 'name' | 'environmentIds'>;
};
const path = 'network-maps';

export async function listDiagrams(signal?: AbortSignal) {
  return (await axios.get<Summary[]>(path, { signal })).data;
}

export async function getDiagram(id: string, signal?: AbortSignal) {
  if (!/^[a-zA-Z0-9_-]{1,64}$/.test(id)) throw new Error('Invalid diagram ID');
  return (await axios.get<Diagram>(`${path}/${id}`, { signal })).data;
}

export async function saveDiagram(
  body: DiagramBody,
  previous?: Diagram,
  access: Diagram['access'] = 'private'
) {
  const payload = { revision: previous?.revision ?? 0, body, access };
  if (new Blob([JSON.stringify(payload)]).size > maxDiagramBytes) {
    throw new RangeError('Diagram exceeds the 512 KiB limit.');
  }
  const response = previous
    ? await axios.put<Diagram>(`${path}/${previous.id}`, payload)
    : await axios.post<Diagram>(path, payload);
  return response.data;
}

export async function deleteDiagram({ id, revision }: Diagram) {
  await axios.delete(`${path}/${id}`, { params: { revision } });
}
