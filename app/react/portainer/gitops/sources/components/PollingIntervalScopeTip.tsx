import { TextTip } from '@@/Tip/TextTip';

export function PollingIntervalScopeTip() {
  return (
    <TextTip>
      This interval only applies to regular stacks linked to this source. For
      Docker Standalone, each stack’s Deployments tab controls whether polling
      triggers a deployment, requests approval or skips that stack.
    </TextTip>
  );
}
