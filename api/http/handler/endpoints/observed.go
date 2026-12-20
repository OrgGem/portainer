package endpoints

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/traffic"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"github.com/portainer/portainer/pkg/libhttp/response"
	"golang.org/x/sync/singleflight"
)

type observationReads struct {
	flight singleflight.Group
	slots  chan struct{}
}

// @id EndpointTopologyObserved
// @summary Aggregate completed requests and sessions from managed HAProxy access logs
// @description Administrator only. From and SampledAt delimit the effective interval in Unix seconds, end exclusive. Returns no individual log records.
// @tags endpoints
// @security ApiKeyAuth
// @security jwt
// @produce json
// @param id path int true "Environment ID"
// @param window query int false "Window in seconds" Enums(60,300,900,3600) default(300)
// @success 200 {object} traffic.Observed
// @failure 400 "Invalid environment or window"
// @failure 403 "Access denied"
// @router /endpoints/{id}/topology/observed [get]
func (h *Handler) endpointTopologyObserved(w http.ResponseWriter, r *http.Request) *httperror.HandlerError {
	w.Header().Set("Cache-Control", "no-store")
	ep, denied := h.topologyEndpoint(r)
	if denied != nil {
		return denied
	}
	if ep.Type != portainer.AgentOnDockerEnvironment && !strings.HasPrefix(ep.URL, "unix://") {
		return httperror.BadRequest("Select Docker Local or Agent", nil)
	}
	window := 300
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) > 1 || len(query) == 1 && len(query["window"]) != 1 {
		return httperror.BadRequest("Invalid window parameter", nil)
	}
	if raw := query.Get("window"); len(query) != 0 {
		switch raw {
		case "60", "300", "900", "3600":
			window, _ = strconv.Atoi(raw)
		default:
			return httperror.BadRequest("Window must be 60, 300, 900 or 3600 seconds", nil)
		}
	}
	// Coalesce concurrent authorized readers only. Keep no response or log
	// cache after completion. Every caller checks endpoint access above.
	// Decouple the shared singleflight read from the first caller's request
	// context so one caller canceling or timing out cannot poison peers.
	timeout := 6 * time.Second
	reqCtx, reqCancel := context.WithTimeout(r.Context(), timeout)
	defer reqCancel()
	key := fmt.Sprintf("%d/%d/%d/%s", ep.ID, ep.Type, window, ep.URL)
	done := h.observations.flight.DoChan(key, func() (any, error) {
		flightCtx, flightCancel := context.WithTimeout(context.Background(), timeout)
		defer flightCancel()
		select {
		case h.observations.slots <- struct{}{}:
			defer func() { <-h.observations.slots }()
		case <-flightCtx.Done():
			return nil, flightCtx.Err()
		}
		return traffic.ReadObserved(flightCtx, h.DataStore.Connection(), ep.ID, window, func() (*client.Client, error) {
			return h.DockerClientFactory.CreateClient(ep, "", &timeout)
		}), nil
	})
	select {
	case result := <-done:
		if result.Err == nil {
			return response.JSON(w, result.Val)
		}
	case <-reqCtx.Done():
	}
	now := time.Now().Unix()
	return response.JSON(w, traffic.Observed{EndpointID: ep.ID, Window: window, From: now - int64(window), SampledAt: now,
		Status: "unavailable", Routes: []traffic.ObservedRoute{}})
}
