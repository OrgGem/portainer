package compose

import (
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/compose/v2/pkg/api"
	"github.com/stretchr/testify/require"
)

func TestServicesMounting(t *testing.T) {
	bind := func(source string) []types.ServiceVolumeConfig {
		return []types.ServiceVolumeConfig{{Type: types.VolumeTypeBind, Source: source}}
	}
	project := &types.Project{
		Volumes: types.Volumes{"v": {DriverOpts: map[string]string{"o": "bind", "device": "/data/compose/1/v"}}},
		Configs: types.Configs{"c": {File: "/data/compose/1/app.conf"}},
		Secrets: types.Secrets{"s": {File: "/run/outside"}},
		Services: types.Services{
			"folder":     {Volumes: bind("/data/compose/1")},
			"inside":     {Volumes: bind("/data/compose/1/html")},
			"device":     {Volumes: []types.ServiceVolumeConfig{{Type: types.VolumeTypeVolume, Source: "v"}}},
			"config":     {Configs: []types.ServiceConfigObjConfig{{Source: "c"}}},
			"follows":    {VolumesFrom: []string{"inherits:ro"}},
			"inherits":   {VolumesFrom: []string{"inside"}},
			"sibling":    {Volumes: bind("/data/compose/10/html")},
			"parent":     {Volumes: bind("/data/compose")},
			"secret":     {Secrets: []types.ServiceSecretConfig{{Source: "s"}}},
			"stateless":  {},
			"from-other": {VolumesFrom: []string{"container:x"}},
		},
	}

	require.Equal(t, []string{"config", "device", "folder", "follows", "inherits", "inside"}, servicesMounting(project, "/data/compose/1/"))
}

func TestRecreateServices(t *testing.T) {
	opts := api.CreateOptions{}
	recreateServices(&opts, []string{"a"})
	require.Equal(t, api.CreateOptions{Services: []string{"a"}, Recreate: api.RecreateForce, RecreateDependencies: api.RecreateDiverged, Inherit: true}, opts)

	all := api.CreateOptions{Recreate: api.RecreateForce}
	recreateServices(&all, []string{"a"})
	require.Equal(t, api.CreateOptions{Recreate: api.RecreateForce}, all)
}
