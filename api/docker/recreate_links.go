package docker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/docker/runtimepolicy"
	"github.com/rs/zerolog/log"
)

// Unmanaged and Observe Only recreates may have no durable policy journal.
// Retain only the IDs needed to verify a confirmed Start after a lost response.
// This worker never starts, stops, renames or removes Docker containers.
const pendingLinksKey = "docker-recreate-links-v1"

type pendingLinks struct {
	Endpoint                                  portainer.EndpointID
	Original, Replacement, Name, Marker, Node string
	OriginalNetworks                          string
}

func readPendingLinks(tx portainer.ReadTransaction) ([]pendingLinks, error) {
	var items []pendingLinks
	err := tx.GetObject("settings", []byte(pendingLinksKey), &items)
	if dataservices.IsErrObjectNotFound(err) {
		return nil, nil
	}
	return items, err
}

func (c *ContainerService) retryRecreateHandoff(endpoint *portainer.Endpoint, node string, op *recreateOperation) error {
	if c.dataStore == nil || endpoint.ID <= 0 || !runtimepolicy.Eligible(endpoint) || op.admission.JournalsRecreate() {
		return nil
	}
	entry := pendingLinks{Endpoint: endpoint.ID, Original: op.original.ID, Replacement: op.newID, Name: op.original.Name, Marker: op.creationID, Node: node,
		OriginalNetworks: runtimepolicy.NetworkBindings(op.original.NetworkSettings)}
	if !op.started || entry.Marker == "" || entry.Replacement == "" || entry.Original == entry.Replacement {
		return errors.New("unconfirmed replacement identity")
	}
	err := c.dataStore.Connection().UpdateTx(func(tx portainer.Transaction) error {
		items, err := readPendingLinks(tx)
		if err != nil {
			return err
		}
		for _, item := range items {
			if item == entry {
				return nil
			}
		}
		if len(items) >= 128 {
			return errors.New("too many pending container link transfers")
		}
		return tx.UpdateObject("settings", []byte(pendingLinksKey), append(items, entry))
	})
	if err == nil {
		select {
		case c.linksReady <- struct{}{}:
		default:
		}
	}
	return err
}

// RunRecreateHandoffs reads pending work at startup and sleeps when idle.
// The retry interval is measured from the end of the previous pass.
func (c *ContainerService) RunRecreateHandoffs(ctx context.Context) {
	for ctx.Err() == nil {
		pending, err := c.reconcileRecreateLinks(ctx)
		if err != nil {
			log.Warn().Err(err).Msg("Cannot reconcile pending Docker container links")
		}
		if pending || err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
		} else {
			select {
			case <-ctx.Done():
				return
			case <-c.linksReady:
			}
		}
	}
}

func (c *ContainerService) reconcileRecreateLinks(ctx context.Context) (bool, error) {
	db := c.dataStore.Connection()
	items, err := readPendingLinks(db)
	if err != nil || len(items) == 0 {
		return false, err
	}
	// Bound retries and rotate unconfirmed entries so one unavailable endpoint
	// cannot starve others. Docker calls never hold a database transaction.
	attempted := make(map[pendingLinks]bool)
	for _, item := range items[:min(3, len(items))] {
		if ctx.Err() != nil {
			return true, nil
		}
		child, cancel := context.WithTimeout(ctx, 5*time.Second)
		attempted[item] = c.reconcileRecreateLink(child, item)
		cancel()
	}
	var more bool
	err = db.UpdateTx(func(tx portainer.Transaction) error {
		current, err := readPendingLinks(tx)
		if err != nil {
			return err
		}
		var next, retry []pendingLinks
		for _, item := range current {
			if done, tried := attempted[item]; !tried {
				next = append(next, item)
			} else if !done {
				retry = append(retry, item)
			}
		}
		next = append(next, retry...)
		more = len(next) > 0
		if slices.Equal(current, next) {
			return nil
		}
		return tx.UpdateObject("settings", []byte(pendingLinksKey), next)
	})
	return more, err
}

func (c *ContainerService) reconcileRecreateLink(ctx context.Context, item pendingLinks) bool {
	ep, err := c.dataStore.Endpoint().Endpoint(item.Endpoint)
	if dataservices.IsErrObjectNotFound(err) {
		return true
	}
	if err != nil || !runtimepolicy.Eligible(ep) {
		return false
	}
	timeout := 5 * time.Second
	cli, err := c.factory.CreateClient(ep, item.Node, &timeout)
	if err != nil {
		return false
	}
	defer cli.Close()
	op := recreateOperation{cli: cli}
	replacement, err := op.inspect(ctx, item.Replacement)
	if errdefs.IsNotFound(err) {
		return true
	}
	expected := runtimepolicy.Recovery{OriginalNetworks: item.OriginalNetworks}
	if err != nil || !replacement.State.Running || replacement.Name != item.Name || !expected.NetworksRestored(replacement.NetworkSettings) ||
		replacement.Config == nil || item.Marker == "" || replacement.Config.Labels[recreateLabel] != item.Marker {
		return false
	}
	old, err := op.inspect(ctx, item.Original)
	if !errdefs.IsNotFound(err) && (err != nil || old.State.Running || !strings.EqualFold(old.State.Status, "exited") || old.Name != item.Name+"-old") {
		return false
	}
	if err := TransferRecreatedContainer(c.dataStore.Connection(), item.Endpoint, item.Original, item.Replacement); err != nil {
		log.Warn().Err(err).Int("endpoint", int(item.Endpoint)).Msg("Pending Docker link transfer failed")
		return false
	}
	return true
}
