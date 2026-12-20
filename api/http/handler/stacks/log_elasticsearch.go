package stacks

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/http/security"
	"github.com/portainer/portainer/api/stacks/logexport"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"github.com/rs/zerolog/log"
)

// Separate output and input types so a credential can never be echoed.
type elasticSettings struct {
	Version                                     int
	Configured, Managed, Locked, Active, APIKey bool
	Name, Endpoint, IndexPrefix                 string
}

type elasticUpdate struct {
	Version                     *int
	Name, Endpoint, IndexPrefix string
	APIKey, Remove              bool
	Key                         string
}

func (h *Handler) elasticCatalog() map[portainer.EndpointID]logexport.ElasticTarget {
	if h.exports == nil {
		return nil
	}
	return h.exports.elastic
}

func (h *Handler) elasticSettings(id portainer.EndpointID, reg collectorRegistration, c logexport.Config) elasticSettings {
	catalog := h.elasticCatalog()
	_, locked := catalog[id]
	t, ok := reg.ElasticsearchTarget(id, catalog)
	return elasticSettings{Version: reg.ElasticVersion, Configured: ok, Locked: locked, Managed: reg.ContainerID != "" && reg.LocalExportRoot == "",
		Active: slices.ContainsFunc(c.Rules, func(r logexport.Rule) bool {
			return c.ElasticRule(r) && (r.EnabledBy != 0 || slices.Contains(reg.StoppingRules, r.ID))
		}),
		Name: t.Name, Endpoint: t.Endpoint, IndexPrefix: t.IndexPrefix, APIKey: t.KeyID != ""}
}

func validElasticKey(key string) bool {
	if len(key) > 4096 || strings.ContainsAny(key, "\r\n") {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(key)
	}
	id, value, ok := bytes.Cut(raw, []byte(":"))
	return err == nil && ok && len(id) > 0 && len(value) > 0
}

func (q elasticUpdate) target(id portainer.EndpointID, old *logexport.ElasticTarget) (*logexport.ElasticTarget, error) {
	if q.Remove {
		if old == nil || q.Key != "" {
			return nil, errors.New("Choose an existing connection to remove")
		}
		return nil, nil
	}
	next := &logexport.ElasticTarget{EnvironmentID: id, Name: strings.TrimSpace(q.Name), Endpoint: strings.TrimSuffix(strings.TrimSpace(q.Endpoint), "/"), IndexPrefix: strings.TrimSpace(q.IndexPrefix)}
	if !next.Valid() {
		return nil, errors.New("Check the name, HTTPS endpoint and lowercase index prefix")
	}
	switch {
	case !q.APIKey && q.Key != "":
		return nil, errors.New("Select API key authentication to provide a key")
	case !q.APIKey:
	case q.Key == "":
		if old == nil || old.KeyID == "" || old.Endpoint != next.Endpoint || old.EnvironmentID != id {
			return nil, errors.New("Provide a new encoded Elasticsearch API key for this endpoint")
		}
		next.KeyID = old.KeyID
	case validElasticKey(q.Key):
		next.KeyID = uuid.NewString()
	default:
		return nil, errors.New("Enter the encoded Elasticsearch API key without the ApiKey prefix")
	}
	return next, nil
}

// @id LogElasticsearchUpdate
// @summary Set or remove the managed Elasticsearch connection
// @description Global administrator only. Key is a write-only encoded API key. Remove requires all Elasticsearch routes to be stopped.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param environmentId query int true "Docker environment ID"
// @param body body elasticUpdate true "Connection settings including the last observed version"
// @success 200 {object} elasticSettings
// @failure 409 "Version changed, connection locked, or collector unavailable"
// @router /stacks/log-mappings/elasticsearch [put]
func (h *Handler) logElasticsearchUpdate(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.logElasticsearch(w, r)
}

type elasticCheck struct{ Version int }
type elasticCheckResult struct{ OK bool }

// @id LogElasticsearchCheck
// @summary Check the saved Elasticsearch connection from the managed collector
// @description Global administrator only. Checks cluster health without indexing an event.
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @accept json
// @produce json
// @param environmentId query int true "Docker environment ID"
// @param body body elasticCheck true "Last observed connection version"
// @success 200 {object} elasticCheckResult
// @failure 409 "Version changed or Elasticsearch cluster health check failed"
// @router /stacks/log-mappings/elasticsearch [post]
func (h *Handler) logElasticsearchCheck(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	return h.logElasticsearch(w, r)
}

// @id LogElasticsearchSettings
// @summary Read the managed Elasticsearch connection
// @tags stacks
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param environmentId query int true "Docker environment ID"
// @success 200 {object} elasticSettings
// @router /stacks/log-mappings/elasticsearch [get]
func (h *Handler) logElasticsearch(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	user, err := security.RetrieveRestrictedRequestContext(r)
	if err != nil || !user.IsAdmin {
		return httperror.Forbidden("Administrator required", nil)
	}
	id, err := strconv.Atoi(r.URL.Query().Get("environmentId"))
	if err != nil || id < 1 {
		return httperror.BadRequest("Invalid environment", nil)
	}
	ep, err := h.DataStore.Endpoint().Endpoint(portainer.EndpointID(id))
	if err != nil || !h.logEnvironmentAvailable(ep) || h.requestBouncer.AuthorizedEndpointOperation(r, ep) != nil {
		return httperror.Forbidden("Docker access required", nil)
	}
	var q elasticUpdate
	if r.Method != http.MethodGet && (decodeControlPayload(w, r, &q, 8192) != nil || q.Version == nil) {
		return httperror.BadRequest("Expected versioned Elasticsearch settings", nil)
	}
	// Serialize changes with activation, stop acknowledgement and image changes.
	lock := h.collectorLock(ep.ID)
	lock.Lock()
	defer lock.Unlock()
	reg, err := h.registration(ep.ID)
	if err != nil {
		return httperror.InternalServerError("Cannot read collector", err)
	}
	c, err := logexport.Read(h.DataStore, ep.ID)
	if err != nil {
		return httperror.InternalServerError("Cannot read export rules", err)
	}
	state := h.elasticSettings(ep.ID, reg, c)
	if r.Method == http.MethodGet {
		return response.JSON(w, state)
	}
	if *q.Version != state.Version || !state.Managed || reg.ImageChange != nil {
		return httperror.Conflict("Refresh the connection and check the managed Vector collector", nil)
	}
	var next *logexport.ElasticTarget
	if r.Method == http.MethodPut {
		if state.Locked {
			return httperror.Conflict("This connection is managed by Portainer Server configuration", nil)
		}
		if state.Active || reg.PendingStop {
			return httperror.Conflict("Stop Elasticsearch exports and wait for Vector to confirm before editing the connection", nil)
		}
		next, err = q.target(ep.ID, reg.ElasticConnection)
		if err != nil {
			return httperror.BadRequest(err.Error(), nil)
		}
	} else if !state.Configured || q.Key != "" || q.Name != "" || q.Endpoint != "" || q.IndexPrefix != "" || q.Remove || q.APIKey {
		return httperror.BadRequest("Test a saved connection by version only", nil)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	d, err := h.DockerClientFactory.CreateClient(ep, "", nil)
	if err != nil {
		return httperror.Conflict("Cannot reach the environment", nil)
	}
	defer d.Close()
	info, err := d.Info(ctx)
	if err != nil || info.ID == "" || info.ID != reg.HostID {
		return httperror.Conflict("Cannot verify the registered Docker host", nil)
	}
	v, err := d.ContainerInspect(ctx, reg.ContainerID)
	if err != nil || !ownsCollector(v, reg, ep.ID) || !reg.Runtime.Matches(v) || v.Image == "" {
		return httperror.Conflict("Cannot verify the registered Vector container", nil)
	}
	if r.Method == http.MethodPost {
		if !v.State.Running || v.State.Restarting || v.State.Paused || reg.Paused {
			return httperror.Conflict("Start the managed Vector collector before testing", nil)
		}
		t, _ := reg.ElasticsearchTarget(ep.ID, h.elasticCatalog())
		if checkElasticConnection(ctx, d, reg, t) != nil {
			return httperror.Conflict("Vector could not verify Elasticsearch cluster health. Check connectivity, TLS, credentials and monitor privileges", nil)
		}
		return response.JSON(w, elasticCheckResult{OK: true})
	}
	// Run transient file helpers with the inspected image ID even for a tagged collector.
	helper := reg
	helper.InstalledImage = v.Image
	changeKey := func(id, key string) error { return writeElasticKey(ctx, d, helper, id, key) }
	save := func(updated collectorRegistration) error {
		return h.DataStore.Connection().UpdateObject(logexport.Bucket, collectorKey(ep.ID), &updated)
	}
	if err := persistElasticConnection(&reg, next, q.Key, changeKey, save); err != nil {
		return httperror.Conflict(err.Error(), nil)
	}
	log.Info().Int("actor", int(user.UserID)).Int("environment", id).Bool("configured", next != nil).Msg("Elasticsearch log connection updated")
	return response.JSON(w, h.elasticSettings(ep.ID, reg, c))
}

// Write each replacement to a new private file first. The previous reference
// remains valid until the database commits. Remember incomplete removals so
// cleanup can be retried without ever resubmitting a credential.
func persistElasticConnection(reg *collectorRegistration, next *logexport.ElasticTarget, key string, write func(string, string) error, save func(collectorRegistration) error) error {
	if reg.ElasticRetiredKey != "" {
		if write(reg.ElasticRetiredKey, "") != nil {
			return errors.New("Cannot remove the previous Elasticsearch key from the collector")
		}
		reg.ElasticRetiredKey = ""
	}
	updated := *reg
	if key != "" && write(next.KeyID, key) != nil {
		return errors.New("Cannot store the Elasticsearch key on the collector")
	}
	if old := reg.ElasticConnection; old != nil && (next == nil || old.KeyID != next.KeyID) {
		updated.ElasticRetiredKey = old.KeyID
	}
	updated.ElasticVersion++
	updated.ElasticConnection = next
	if save(updated) != nil {
		if key != "" && write(next.KeyID, "") != nil {
			return errors.New("Cannot save settings or remove the staged key. Revoke the new key in Elasticsearch")
		}
		return errors.New("Cannot save the Elasticsearch connection")
	}
	*reg = updated
	if updated.ElasticRetiredKey != "" {
		if write(updated.ElasticRetiredKey, "") != nil {
			return errors.New("Connection updated but the previous key file could not be removed. Revoke the old key and refresh the settings")
		}
		updated.ElasticRetiredKey = ""
		if save(updated) == nil {
			*reg = updated
		}
	}
	return nil
}
