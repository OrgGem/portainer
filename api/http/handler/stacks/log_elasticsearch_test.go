package stacks

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	"github.com/stretchr/testify/require"
)

func TestElasticAdminOnly(t *testing.T) {
	h := Handler{}
	for _, method := range []string{"GET", "PUT", "POST"} {
		req := httptest.NewRequest(method, "/", nil)
		w := httptest.NewRecorder()
		require.Equal(t, http.StatusForbidden, h.logElasticsearch(w, req).StatusCode)
		req = req.WithContext(security.StoreRestrictedRequestContext(req, &security.RestrictedRequestContext{IsAdmin: false}))
		require.Equal(t, http.StatusForbidden, h.logElasticsearch(w, req).StatusCode)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		req = req.WithContext(security.StoreRestrictedRequestContext(req, &security.RestrictedRequestContext{IsAdmin: true}))
		require.Equal(t, http.StatusBadRequest, h.logElasticsearch(w, req).StatusCode)
	}
}

func TestElasticKeyBoundToEnvironmentAndEndpoint(t *testing.T) {
	q := elasticUpdate{Name: "Orders", Endpoint: "https://search.example.com:9200/", IndexPrefix: "orders", APIKey: true, Key: base64.StdEncoding.EncodeToString([]byte("test-id:sample-key"))}
	target, err := q.target(2, nil)
	require.NoError(t, err)
	require.NotEmpty(t, target.KeyID)
	require.Equal(t, "https://search.example.com:9200", target.Endpoint)
	reg := collectorRegistration{ContainerID: "collector", ElasticConnection: target}
	h := Handler{}
	state := h.elasticSettings(2, reg, logexport.Config{})
	require.True(t, state.APIKey && state.Configured && state.Managed && !state.Locked)
	require.False(t, h.elasticSettings(1, reg, logexport.Config{}).Configured)
	config, err := target.CheckConfig()
	require.NoError(t, err)
	require.Contains(t, string(config), "SECRET[elastic.key]")
	require.Contains(t, string(config), "/config/elastic-"+target.KeyID+".json")
	for _, v := range []any{reg, state, json.RawMessage(config)} {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		require.NotContains(t, string(b), q.Key)
		require.NotContains(t, string(b), "sample-key")
	}
	rotated, err := q.target(2, target)
	require.NoError(t, err)
	require.NotEqual(t, target.KeyID, rotated.KeyID)
	require.Equal(t, target.Fingerprint(), rotated.Fingerprint())
	q.Key = ""
	kept, err := q.target(2, target)
	require.NoError(t, err)
	require.Equal(t, target.KeyID, kept.KeyID)
	_, err = q.target(1, target)
	require.Error(t, err)
	q.Endpoint = "https://different.example.com"
	_, err = q.target(2, target)
	require.Error(t, err)
	for _, invalid := range []string{"ApiKey sample", "bad\nkey", "dGVzdA==", "Og=="} {
		q.Key = invalid
		_, err = q.target(2, target)
		require.Error(t, err)
	}
	q.APIKey = false
	q.Key = ""
	for _, u := range []string{"http://search.example.com", "https://host:65536", "https://host:0", "https://user:pass@host", "https://localhost.", "https://[::1]", "https://169.254.169.254", "https://host?query=1", "https://host/#fragment", "https://host/${VARIABLE}"} {
		q.Endpoint = u
		_, err = q.target(2, nil)
		require.Error(t, err, u)
	}
}

func TestElasticSettingsHonorServerTargetAndPendingStop(t *testing.T) {
	provisioned := logexport.ElasticTarget{EnvironmentID: 1, Name: "Fixed", IndexPrefix: "infra", Endpoint: "https://infra.example.com"}
	local := logexport.ElasticTarget{EnvironmentID: 1, Name: "Local", IndexPrefix: "local", Endpoint: "https://local.example.com"}
	h := Handler{exports: &logRuntime{elastic: map[portainer.EndpointID]logexport.ElasticTarget{1: provisioned}}}
	reg := collectorRegistration{ContainerID: "collector", ElasticConnection: &local, StoppingRules: []string{"rule"}}
	c := logexport.Config{Destinations: []logexport.Destination{{Kind: logexport.ElasticKind, ID: "dest"}}, Rules: []logexport.Rule{{ID: "rule", Definition: logexport.Definition{DestinationID: "dest"}}}}
	current := h.elasticSettings(1, reg, c)
	require.True(t, current.Active && current.Locked)
	require.Equal(t, provisioned.Name, current.Name)
	reg.StoppingRules = nil
	require.False(t, h.elasticSettings(1, reg, c).Active)
	c.Rules[0].EnabledBy = 2
	require.True(t, h.elasticSettings(1, reg, c).Active)
}

func TestElasticRotatePreservesOldKeyOnFailure(t *testing.T) {
	old := &logexport.ElasticTarget{KeyID: "old"}
	next := &logexport.ElasticTarget{KeyID: "new"}
	reg := collectorRegistration{ElasticConnection: old}
	var ops []string
	write := func(id, key string) error {
		if key != "" {
			ops = append(ops, "write "+id)
		} else {
			ops = append(ops, "delete "+id)
		}
		return nil
	}
	failed := func(collectorRegistration) error { return errors.New("unavailable") }
	require.Error(t, persistElasticConnection(&reg, next, "input", write, failed))
	require.Equal(t, []string{"write new", "delete new"}, ops)
	require.Equal(t, old, reg.ElasticConnection)
	require.Zero(t, reg.ElasticVersion)
	ops = nil
	save := func(s collectorRegistration) error {
		ops = append(ops, "save")
		return nil
	}
	require.NoError(t, persistElasticConnection(&reg, next, "input", write, save))
	require.Equal(t, []string{"write new", "save", "delete old", "save"}, ops)
	require.Equal(t, next, reg.ElasticConnection)
	require.Equal(t, 1, reg.ElasticVersion)
	ops = nil
	require.NoError(t, persistElasticConnection(&reg, nil, "", write, save))
	require.Equal(t, []string{"save", "delete new", "save"}, ops)
	require.Nil(t, reg.ElasticConnection)
	require.Equal(t, 2, reg.ElasticVersion)
}
