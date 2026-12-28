import { Settings } from '../types';

import { BuildPolicyPanel } from './BuildPolicyPanel';
import { DeploymentPolicyPanel } from './DeploymentPolicyPanel';
import { RuntimeResourcePolicyPanel } from './RuntimeResourcePolicyPanel';

type PolicySettings = Pick<
  Settings,
  'ComposeBuildPolicy' | 'DeploymentPolicy' | 'RuntimeResourcePolicy'
>;

export function ResourcePolicies({ settings }: { settings: PolicySettings }) {
  return (
    <section
      id="resource-policies"
      aria-labelledby="resource-policies-title"
      tabIndex={-1}
      className="space-y-4"
    >
      <div>
        <h2 id="resource-policies-title" className="text-lg font-semibold">
          Resource Policies
        </h2>
        <p>
          Set global limits for Docker Standalone. Environments connected to the
          same Docker host share its budget. Observe Only keeps global settings
          in effect. In Static and Hybrid modes, host policies can only tighten
          these limits. Save each policy separately.
        </p>
      </div>
      <DeploymentPolicyPanel policy={settings.DeploymentPolicy} />
      <BuildPolicyPanel policy={settings.ComposeBuildPolicy} />
      <RuntimeResourcePolicyPanel policy={settings.RuntimeResourcePolicy} />
    </section>
  );
}
