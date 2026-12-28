package portainer

import "errors"

// DeploymentPolicy controls managed Compose deployments per Docker daemon
// through this Portainer server. It does not allocate CPU or memory.
type DeploymentPolicy struct {
	Enabled                  bool `json:"Enabled"`
	MaxConcurrentDeployments int  `json:"MaxConcurrentDeployments" minimum:"1" maximum:"8"`
	CooldownSeconds          int  `json:"CooldownSeconds" minimum:"0" maximum:"3600"`
}

// DefaultDeploymentPolicy preserves existing deployment behavior until enabled.
func DefaultDeploymentPolicy() DeploymentPolicy {
	return DeploymentPolicy{MaxConcurrentDeployments: 1, CooldownSeconds: 30}
}

func (s *Settings) EffectiveDeploymentPolicy() DeploymentPolicy {
	if s == nil || s.DeploymentPolicy == nil {
		return DefaultDeploymentPolicy()
	}
	return *s.DeploymentPolicy
}

func (p DeploymentPolicy) Validate() error {
	if p.MaxConcurrentDeployments < 1 || p.MaxConcurrentDeployments > 8 {
		return errors.New("concurrent deployments must be between 1 and 8")
	}
	if p.CooldownSeconds < 0 || p.CooldownSeconds > 3600 {
		return errors.New("deployment cooldown must be between 0 and 3600 seconds")
	}
	return nil
}
