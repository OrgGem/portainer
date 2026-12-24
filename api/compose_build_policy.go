package portainer

import "fmt"

type ComposeBuildMemoryBasis string

const (
	ComposeBuildMemoryBasisTotal     ComposeBuildMemoryBasis = "total"
	ComposeBuildMemoryBasisAvailable ComposeBuildMemoryBasis = "available"
)

const (
	ComposeBuildMaxCPUPercent             = 50
	ComposeBuildMaxTotalMemoryPercent     = 50
	ComposeBuildMaxAvailableMemoryPercent = 90
)

// ComposeBuildPolicy is a shared budget for all managed builds on a Docker host.
// The ceiling is deliberately not overridable by individual stacks.
type ComposeBuildPolicy struct {
	CPUPercent                 int                     `json:"CPUPercent"`
	MemoryPercent              int                     `json:"MemoryPercent"`
	MemoryBasis                ComposeBuildMemoryBasis `json:"MemoryBasis"`
	MaxConcurrentBuilds        int                     `json:"MaxConcurrentBuilds"`
	AutoConfigureBuilderCgroup bool                    `json:"AutoConfigureBuilderCgroup"`
	AllowHostNetwork           bool                    `json:"AllowHostNetwork"`
	UseLegacyBuild             bool                    `json:"UseLegacyBuild"`
}

func DefaultComposeBuildPolicy() ComposeBuildPolicy {
	return ComposeBuildPolicy{
		CPUPercent:          50,
		MemoryPercent:       50,
		MemoryBasis:         ComposeBuildMemoryBasisTotal,
		MaxConcurrentBuilds: 1,
	}
}

func (p ComposeBuildPolicy) EffectiveMemoryBasis() ComposeBuildMemoryBasis {
	if p.MemoryBasis == "" {
		return ComposeBuildMemoryBasisTotal
	}
	return p.MemoryBasis
}

func (p ComposeBuildPolicy) Normalized() ComposeBuildPolicy {
	p.MemoryBasis = p.EffectiveMemoryBasis()
	return p
}

func (p ComposeBuildPolicy) Validate() error {
	basis := p.EffectiveMemoryBasis()
	var maxMemoryPercent int
	switch basis {
	case ComposeBuildMemoryBasisTotal:
		maxMemoryPercent = ComposeBuildMaxTotalMemoryPercent
	case ComposeBuildMemoryBasisAvailable:
		maxMemoryPercent = ComposeBuildMaxAvailableMemoryPercent
	default:
		return fmt.Errorf("build memory basis must be %q or %q", ComposeBuildMemoryBasisTotal, ComposeBuildMemoryBasisAvailable)
	}
	if p.CPUPercent < 1 || p.CPUPercent > ComposeBuildMaxCPUPercent {
		return fmt.Errorf("build CPU percentage must be an integer between 1 and %d", ComposeBuildMaxCPUPercent)
	}
	if p.MemoryPercent < 1 || p.MemoryPercent > maxMemoryPercent {
		return fmt.Errorf("build memory percentage must be an integer between 1 and %d for %s host memory", maxMemoryPercent, basis)
	}
	if p.MaxConcurrentBuilds < 1 || p.MaxConcurrentBuilds > 8 {
		return fmt.Errorf("concurrent builds must be between 1 and 8; all builds share the host budget")
	}
	return nil
}

func (s *Settings) EffectiveComposeBuildPolicy() ComposeBuildPolicy {
	if s.ComposeBuildPolicy == nil {
		return DefaultComposeBuildPolicy()
	}
	return s.ComposeBuildPolicy.Normalized()
}
