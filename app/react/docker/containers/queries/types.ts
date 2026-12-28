import { NetworkId } from '../../networks/types';
import { ContainerId, ContainerStatus } from '../types';

export interface Filters {
  id?: ContainerId[];
  label?: string[];
  name?: string[];
  network?: NetworkId[];
  status?: ContainerStatus[];
}

export type ContainerProcesses = {
  Processes: Array<Array<string>>;
  Titles: Array<string>;
};
