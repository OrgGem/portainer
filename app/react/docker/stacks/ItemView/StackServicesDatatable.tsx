import { ListIcon } from 'lucide-react';

import { useCurrentEnvironment } from '@/react/hooks/useCurrentEnvironment';

import { ServicesDatatable } from '../../services/ListView/ServicesDatatable';

import { StackVolumes } from './StackVolumes';
import { useSwarmStackResources } from './useSwarmStackServices';

export function StackServicesDatatable({ name }: { name: string }) {
  const servicesQuery = useSwarmStackResources(name);
  const { containersQuery } = servicesQuery;
  const environment = useCurrentEnvironment().data;

  return (
    <>
      <ServicesDatatable
        dataset={servicesQuery.data}
        titleIcon={ListIcon}
        onRefresh={servicesQuery.refetch}
        tableKey="stack-services"
      />
      {environment && (
        <StackVolumes
          environment={environment}
          containers={containersQuery.data}
          isError={containersQuery.isError}
          isSwarm
        />
      )}
    </>
  );
}
