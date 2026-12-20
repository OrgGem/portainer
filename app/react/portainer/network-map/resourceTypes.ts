import {
  Box,
  Cloud,
  Database,
  Folder,
  Globe,
  Network,
  Route,
  Server,
  Workflow,
} from 'lucide-react';

export const resourceTypes = {
  container: { label: 'Container', group: 'Standalone', Icon: Box },
  network: { label: 'Network', group: 'Networks', Icon: Network },
  volume: { label: 'Named volume', group: 'Volumes', Icon: Database },
  bind: { label: 'Bind mount', group: 'Bind mounts', Icon: Folder },
  listener: { label: 'HAProxy listener', group: 'HAProxy', Icon: Server },
  route: { label: 'HAProxy rule', group: 'HAProxy', Icon: Route },
  external: { label: 'External backend', group: 'HAProxy', Icon: Globe },
  collector: { label: 'Log pipeline', group: 'Log mappings', Icon: Workflow },
  destination: { label: 'Log destination', group: 'Log mappings', Icon: Cloud },
};
