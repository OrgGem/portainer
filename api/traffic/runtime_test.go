package traffic

import (
	"testing"

	"github.com/portainer/portainer/api/docker/runtimeoptions"
	"github.com/stretchr/testify/require"
)

func TestProofBindsContainerSettings(t *testing.T) {
	p := Pair{Token: "verified", Gateway: Gateway{Runtime: &runtimeoptions.Options{Network: "app", Env: []runtimeoptions.Variable{{Name: "TZ", Value: "UTC"}}}}}
	checked := proof{pair: p}
	receipt := p.public()
	require.Empty(t, receipt.Runtime.Env[0].Value)
	require.True(t, receipt.Runtime.Env[0].Keep)
	require.True(t, checked.matches(receipt, p))
	candidate := p
	candidate.Runtime = &runtimeoptions.Options{Network: "app", Env: []runtimeoptions.Variable{{Name: "TZ", Value: "Europe/Paris"}}}
	require.False(t, checked.matches(receipt, candidate))
	receipt.Runtime.Network = "other"
	require.False(t, checked.matches(receipt, p))
}
