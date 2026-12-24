package portainer

import (
	"encoding/json"
	"testing"
)

func TestComposeBuildPolicyModesDefaultOffAndRemainBackwardCompatible(t *testing.T) {
	t.Parallel()

	defaults := DefaultComposeBuildPolicy()
	if defaults.AllowHostNetwork || defaults.UseLegacyBuild {
		t.Fatalf("build mode features must be opt-in by default, got %+v", defaults)
	}
	if defaults.MemoryBasis != ComposeBuildMemoryBasisTotal {
		t.Fatalf("default memory basis must be total, got %q", defaults.MemoryBasis)
	}

	var settings Settings
	if err := json.Unmarshal([]byte(`{"ComposeBuildPolicy":{"CPUPercent":50,"MemoryPercent":50,"MaxConcurrentBuilds":1,"AutoConfigureBuilderCgroup":false}}`), &settings); err != nil {
		t.Fatalf("decode pre-existing settings: %v", err)
	}

	got := settings.EffectiveComposeBuildPolicy()
	if got.AllowHostNetwork || got.UseLegacyBuild {
		t.Fatalf("settings without the new fields must keep both features disabled, got %+v", got)
	}
	if got.MemoryBasis != ComposeBuildMemoryBasisTotal {
		t.Fatalf("settings without MemoryBasis must default to total, got %q", got.MemoryBasis)
	}
}

func TestComposeBuildPolicyMemoryBasisValidation(t *testing.T) {
	t.Parallel()

	valid := []ComposeBuildPolicy{
		{CPUPercent: 50, MemoryPercent: 50, MaxConcurrentBuilds: 1},
		{CPUPercent: 50, MemoryPercent: 50, MemoryBasis: ComposeBuildMemoryBasisTotal, MaxConcurrentBuilds: 1},
		{CPUPercent: 50, MemoryPercent: 90, MemoryBasis: ComposeBuildMemoryBasisAvailable, MaxConcurrentBuilds: 1},
		{CPUPercent: 1, MemoryPercent: 1, MemoryBasis: ComposeBuildMemoryBasisAvailable, MaxConcurrentBuilds: 8},
	}
	for _, p := range valid {
		if err := p.Validate(); err != nil {
			t.Fatalf("expected valid policy %+v, got error: %v", p, err)
		}
	}

	invalid := []ComposeBuildPolicy{
		{CPUPercent: 50, MemoryPercent: 51, MaxConcurrentBuilds: 1},
		{CPUPercent: 50, MemoryPercent: 51, MemoryBasis: ComposeBuildMemoryBasisTotal, MaxConcurrentBuilds: 1},
		{CPUPercent: 50, MemoryPercent: 91, MemoryBasis: ComposeBuildMemoryBasisAvailable, MaxConcurrentBuilds: 1},
		{CPUPercent: 50, MemoryPercent: 0, MemoryBasis: ComposeBuildMemoryBasisAvailable, MaxConcurrentBuilds: 1},
		{CPUPercent: 50, MemoryPercent: 50, MemoryBasis: "free", MaxConcurrentBuilds: 1},
	}
	for _, p := range invalid {
		if err := p.Validate(); err == nil {
			t.Fatalf("expected invalid policy %+v to fail validation", p)
		}
	}
}
