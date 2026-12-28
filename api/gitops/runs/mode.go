package runs

import portainer "github.com/portainer/portainer/api"

const (
	Manual    = "manual"
	Automatic = "automatic"
	Approval  = "approval"
)

// EffectiveMode describes existing stacks without changing what a later source
// schedule or webhook can do. New settings always persist an explicit choice.
func EffectiveMode(s *portainer.Stack, scheduled bool) string {
	if s.GitApprovalRequired {
		return Approval
	}
	if s.DeploymentMode != "" {
		return s.DeploymentMode
	}
	if scheduled || (s.AutoUpdate != nil && (s.AutoUpdate.Webhook != "" || s.AutoUpdate.Interval != "")) {
		return Automatic
	}
	return Manual
}
