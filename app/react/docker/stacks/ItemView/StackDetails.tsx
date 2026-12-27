import { useRouter } from '@uirouter/react';
import { Edit2, List, Settings, History } from 'lucide-react';
import _ from 'lodash';
import { useMemo } from 'react';

import { FileDeployments } from '@/react/portainer/gitops/deployments/FileDeployments';
import { Deployments } from '@/react/portainer/gitops/deployments/Deployments';
import { useEnvironmentId } from '@/react/hooks/useEnvironmentId';
import { Stack, StackType } from '@/react/common/stacks/types';
import { useStackFile } from '@/react/common/stacks/queries/useStackFile';
import { isGitConfigDiverged } from '@/react/portainer/gitops/utils';
import { useCurrentUser } from '@/react/hooks/useUser';
import { StackProposal } from '@/react/portainer/traffic/StackProposal';
import { TrafficPanel } from '@/react/portainer/traffic/TrafficView';
import { LogEditor } from '@/react/portainer/log-mappings/LogEditor';
import { StackVaultTab } from '@/react/portainer/vault-mappings/StackVaultTab';

import { WidgetBody, Widget } from '@@/Widget';
import { Tab, useCurrentTabIndex, WidgetTabs } from '@@/Widget/WidgetTabs';

import { useContainers } from '../../containers/queries/useContainers';
import { validateYAML } from '../common/stackYamlValidation';
import { extractContainerNames } from '../common/container-names';

import { StackEditorTab } from './StackEditorTab/StackEditorTab';
import { StackInfoTab } from './StackInfoTab/StackInfoTab';
import { ConfigurationTab } from './StackControls/ConfigurationTab';
import { useStackAction, useStackControls } from './StackControls/queries';

function showEditorTab(
  isExternal: boolean,
  stack: Stack | undefined,
  fileQueryLoading: boolean
) {
  return (
    !isExternal &&
    !isExternal &&
    !!stack &&
    !fileQueryLoading &&
    (!stack.GitConfig || stack.FromAppTemplate)
  );
}

export function StackDetails({
  isExternal,
  isOrphaned,
  isOrphanedRunning,
  isRegular,
  stackName,
  stack,
}: {
  isOrphaned: boolean;
  isExternal: boolean;
  isOrphanedRunning: boolean;
  isRegular: boolean;
  stackName: string;
  stack: Stack | undefined;
}) {
  const router = useRouter();
  const canEdit = useStackAction(stack, 'edit');
  const canDeploy = useStackAction(stack, 'deploy');
  const envId = useEnvironmentId();
  const { user, isPureAdmin: trafficAdmin } = useCurrentUser();
  const controls = useStackControls(stack);
  const enforced =
    user.StandaloneAccessModes?.[envId] === 'enforced' ||
    controls.data?.Enforced;
  const scoped = !trafficAdmin && enforced;
  const allowed = controls.data?.Enforced ? controls.data.Actions : undefined;
  const git = !!stack?.GitConfig || !!controls.data?.Git;
  const canReadFile =
    !scoped ||
    ((allowed?.includes('stacks.edit') || allowed?.includes('config.view')) &&
      (!git || allowed?.includes('git.view')));
  const showConfig = !scoped || allowed?.includes('config.view');
  const showVault = !scoped || allowed?.includes('vault.view');
  const showLogs = !scoped || allowed?.includes('vector.view');
  const showDeployments =
    !scoped ||
    (git ? allowed?.includes('git.history') : allowed?.includes('stacks.view'));
  const showTraffic =
    trafficAdmin ||
    (scoped ? allowed?.includes('traffic.propose') : canEdit && canDeploy);
  const containerNamesQuery = useContainers(envId, {
    select: (containers) =>
      containers.flatMap((c) => c.Names).map((n) => _.trimStart(n, '/')),
  });
  const shouldLoadFile =
    !stack?.GitConfig ||
    !isGitConfigDiverged(stack.GitConfig, stack.CurrentDeploymentInfo);

  const fileQuery = useStackFile(
    stack?.Id,
    {
      version: stack?.StackFileVersion,
      commitHash: stack?.GitConfig?.ConfigHash,
    },
    {
      enabled: !!canReadFile && shouldLoadFile,
    }
  );

  const stackFileContent = fileQuery.data?.StackFileContent;
  const originalContainerNames = extractContainerNames(stackFileContent);
  const yamlError = validateYAML(
    stackFileContent || '',
    containerNamesQuery.data,
    originalContainerNames
  );

  const tabs: Tab[] = useMemo(() => {
    const infoTab: Tab = {
      name: 'Stack',
      icon: List,
      widget: (
        <Widget>
          <WidgetBody>
            <StackInfoTab
              environmentId={envId}
              isExternal={isExternal}
              isOrphaned={isOrphaned}
              isOrphanedRunning={isOrphanedRunning}
              stackName={stackName}
              isRegular={isRegular}
              stack={stack}
              stackFileContent={stackFileContent}
              yamlError={yamlError}
            />
          </WidgetBody>
        </Widget>
      ),
      selectedTabParam: 'info',
    };

    const editorTab: Tab = {
      name: 'Editor',
      icon: Edit2,
      widget: (
        <Widget>
          <WidgetBody>
            <StackEditorTab
              stack={stack!}
              isOrphaned={isOrphaned}
              originalFileContent={stackFileContent || ''}
              containerNames={containerNamesQuery.data}
              originalContainerNames={originalContainerNames}
              onSubmitSuccess={() =>
                router.stateService.go('.', { tab: 'info' })
              }
            />
          </WidgetBody>
        </Widget>
      ),
      selectedTabParam: 'editor',
    };

    const withEditor =
      canEdit &&
      canDeploy &&
      showEditorTab(isExternal, stack, fileQuery.isLoading);
    const result = withEditor ? [infoTab, editorTab] : [infoTab];
    if (
      stack?.Type === StackType.DockerCompose &&
      !git &&
      !isOrphaned &&
      !isExternal
    ) {
      if (showConfig)
        result.push({
          name: enforced ? 'Configuration' : 'Configuration & permissions',
          icon: Settings,
          selectedTabParam: 'configuration',
          widget: (
            <Widget>
              <WidgetBody>
                <ConfigurationTab stack={stack} />
              </WidgetBody>
            </Widget>
          ),
        });
      if (showVault)
        result.push({
          name: 'Vault mappings',
          icon: Settings,
          selectedTabParam: 'vault',
          widget: (
            <Widget>
              <WidgetBody>
                <StackVaultTab stack={stack} />
              </WidgetBody>
            </Widget>
          ),
        });
    }
    if (
      stack?.Type === StackType.DockerCompose &&
      showDeployments &&
      (!stack.GitConfig || !stack.FromAppTemplate) &&
      !isOrphaned &&
      !isExternal
    ) {
      result.push({
        name: 'Deployments',
        icon: History,
        selectedTabParam: 'deployments',
        widget: (
          <Widget>
            <WidgetBody>
              {stack.GitConfig ? (
                <Deployments key={stack.Id} stackId={stack.Id} />
              ) : (
                <FileDeployments
                  key={stack.Id}
                  stackId={stack.Id}
                  stackName={stack.Name}
                  canDeploy={canDeploy}
                />
              )}
            </WidgetBody>
          </Widget>
        ),
      });
    }
    if (
      showLogs &&
      stack?.Type === StackType.DockerCompose &&
      !isOrphaned &&
      !isExternal
    ) {
      result.push({
        name: 'Log export',
        icon: List,
        selectedTabParam: 'log-export',
        widget: (
          <Widget>
            <WidgetBody>
              <LogEditor environmentId={envId} stackId={stack.Id} />
            </WidgetBody>
          </Widget>
        ),
      });
    }
    if (
      showTraffic &&
      stack?.Type === StackType.DockerCompose &&
      !isExternal &&
      !isOrphaned
    ) {
      result.push({
        name: 'Traffic',
        icon: List,
        selectedTabParam: 'traffic',
        widget: trafficAdmin ? (
          <TrafficPanel key={stack.Id} id={envId} stackId={stack.Id} />
        ) : (
          <StackProposal key={stack.Id} stackId={stack.Id} />
        ),
      });
    }
    return result;
  }, [
    trafficAdmin,
    git,
    enforced,
    showConfig,
    showVault,
    showLogs,
    showDeployments,
    showTraffic,
    envId,
    canEdit,
    canDeploy,
    isExternal,
    isOrphaned,
    isOrphanedRunning,
    stackName,
    isRegular,
    stack,
    stackFileContent,
    yamlError,
    fileQuery.isLoading,
    containerNamesQuery.data,
    originalContainerNames,
    router.stateService,
  ]);

  const currentTabIndex = useCurrentTabIndex(tabs);

  if (tabs.length === 1) {
    return (
      <div className="row">
        <div className="col-sm-12">{tabs[0].widget}</div>
      </div>
    );
  }

  return (
    <>
      <WidgetTabs tabs={tabs} currentTabIndex={currentTabIndex} />
      <div className="row">
        <div className="col-sm-12">{tabs[currentTabIndex].widget}</div>
      </div>
    </>
  );
}
