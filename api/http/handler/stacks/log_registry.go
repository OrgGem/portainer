package stacks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/endpoint"
	"github.com/portainer/portainer/api/stacks/logexport"
)

const legacyImage = "timberio/vector@sha256:de96ff111a4a060b655d75d0d2a3ced2e6d8c83399803b726e4800fc2a1dd343"

func collectorKey(id portainer.EndpointID) []byte { return portainer.LogCollectorKey(id) }
func hostKey(host string) []byte                  { return []byte("collector-host/" + host) }

// Opt-in is for adoption only. Removing a pilot ID never silently reactivates
// the legacy reader or takes management away from an existing installation.
func pilotCollector(id portainer.EndpointID) bool {
	return listedEnvironment("PORTAINER_VECTOR_HOT_RELOAD", id)
}
func listedEnvironment(name string, id portainer.EndpointID) bool {
	for v := range strings.SplitSeq(os.Getenv(name), ",") {
		if strings.TrimSpace(v) == strconv.Itoa(int(id)) {
			return true
		}
	}
	return false
}

func (h *Handler) registration(id portainer.EndpointID) (collectorRegistration, error) {
	var reg collectorRegistration
	err := h.DataStore.Connection().GetObject(logexport.Bucket, collectorKey(id), &reg)
	if dataservices.IsErrObjectNotFound(err) {
		return collectorRegistration{}, nil
	}
	return reg, err
}

var errCollectorOwner = errors.New("Docker host is already registered to another environment")

// Check legacy registrations as well as the daemon index on first claim.
// The endpoint lookup and both writes share the transaction with the claim.
func (h *Handler) registerCollector(ep *portainer.Endpoint, reg collectorRegistration) error {
	db := h.DataStore.Connection()
	return db.UpdateTx(func(tx portainer.Transaction) error {
		var current portainer.Endpoint
		if err := tx.GetObject(endpoint.BucketName, db.ConvertToKey(int(ep.ID)), &current); err != nil {
			return err
		}
		if current.Type != ep.Type || current.URL != ep.URL {
			return errors.New("Docker endpoint changed")
		}
		var previous collectorRegistration
		err := tx.GetObject(logexport.Bucket, collectorKey(ep.ID), &previous)
		if err != nil && !dataservices.IsErrObjectNotFound(err) {
			return err
		}
		if previous.HostID != "" && previous.HostID != reg.HostID {
			return errCollectorOwner
		}
		if ep.Type == portainer.DockerEnvironment && previous.ContainerID == "" {
			var c logexport.Config
			if err := tx.GetObject(logexport.Bucket, []byte(fmt.Sprint(ep.ID)), &c); err != nil && !dataservices.IsErrObjectNotFound(err) {
				return err
			}
			if reg.LocalExportRoot != "" {
				if reg.Migration != localDraining || reg.LocalVersion != c.Version || reg.LocalExportRoot != os.Getenv("PORTAINER_LOG_EXPORT_HOST_ROOT") {
					return logexport.ErrConflict
				}
			} else if slices.ContainsFunc(c.Rules, func(r logexport.Rule) bool { return r.EnabledBy != 0 }) {
				return errors.New("stop legacy readers before installing a Local collector")
			}
		}
		var owner portainer.EndpointID
		err = tx.GetObject(logexport.Bucket, hostKey(reg.HostID), &owner)
		if dataservices.IsErrObjectNotFound(err) {
			matches := 0
			err = tx.GetAllWithKeyPrefix(logexport.Bucket, []byte("collector/"), &collectorRegistration{}, func(o any) (any, error) {
				if o.(*collectorRegistration).HostID == reg.HostID {
					matches++
				}
				return &collectorRegistration{}, nil
			})
			if previous.HostID == reg.HostID {
				matches--
			}
			if matches > 0 {
				return errCollectorOwner
			}
		} else if err == nil && owner != ep.ID {
			return errCollectorOwner
		}
		if err != nil {
			return err
		}
		if err = tx.UpdateObject(logexport.Bucket, hostKey(reg.HostID), ep.ID); err != nil {
			return err
		}
		return tx.UpdateObject(logexport.Bucket, collectorKey(ep.ID), &reg)
	})
}

func (h *Handler) unregisterCollector(ep portainer.EndpointID, reg collectorRegistration) error {
	return h.DataStore.Connection().UpdateTx(func(tx portainer.Transaction) error {
		var owner portainer.EndpointID
		if err := tx.GetObject(logexport.Bucket, hostKey(reg.HostID), &owner); err == nil {
			if owner != ep {
				return errCollectorOwner
			}
			if err = tx.DeleteObject(logexport.Bucket, hostKey(reg.HostID)); err != nil {
				return err
			}
		} else if !dataservices.IsErrObjectNotFound(err) {
			return err
		}
		return tx.DeleteObject(logexport.Bucket, collectorKey(ep))
	})
}

func ownsCollector(v container.InspectResponse, reg collectorRegistration, id portainer.EndpointID) bool {
	img := reg.InstalledImage
	if img == "" {
		img = legacyImage
	}
	if v.ContainerJSONBase == nil || v.ID == "" || v.ID != reg.ContainerID || v.Config == nil || v.State == nil ||
		v.Name != "/"+collectorName || v.Config.Image != img || v.Config.Labels[collectorLabel] != strconv.Itoa(int(id)) {
		return false
	}
	worker := reg.Storage != nil && reg.Storage.HostWorker
	if worker && (reg.LocalExportRoot != "" || v.Config.Labels[workerLabel] != strconv.Itoa(int(id))) {
		return false
	}
	if reg.Volume == "" {
		return false
	}
	expected := map[string]string{"/config": reg.Volume + "-config", "/exports": reg.Volume, "/var/lib/vector": reg.Volume + "-data"}
	for _, m := range v.Mounts {
		if reg.LocalExportRoot != "" && m.Destination == "/exports" {
			if m.Type != "bind" || m.Source != reg.LocalExportRoot || !m.RW {
				return false
			}
			delete(expected, m.Destination)
			continue
		}
		readOnly := m.Destination == "/config" || worker && m.Destination == "/exports"
		if name, ok := expected[m.Destination]; ok && m.Name == name && m.RW != readOnly {
			delete(expected, m.Destination)
		}
	}
	return len(expected) == 0
}

// Serialize legacy activation with an Agent claiming the same daemon. Only
// call Docker outside DB transactions. Old registrations can lack a host index.
func (h *Handler) legacyStartLock(ctx context.Context, ep *portainer.Endpoint) (func(), error) {
	host, err := h.localDaemon(ctx, ep)
	if err != nil {
		return nil, logexport.ErrConflict
	}
	v, _ := h.collectors.LoadOrStore(host, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	conflict := false
	err = h.DataStore.Connection().ViewTx(func(tx portainer.Transaction) error {
		return tx.GetAllWithKeyPrefix(logexport.Bucket, []byte("collector/"), &collectorRegistration{}, func(o any) (any, error) {
			if o.(*collectorRegistration).HostID == host {
				conflict = true
			}
			return &collectorRegistration{}, nil
		})
	})
	if err != nil || conflict {
		mu.Unlock()
		return nil, fmt.Errorf("%w: check for a collector on another environment on this host", logexport.ErrConflict)
	}
	return mu.Unlock, nil
}

func (h *Handler) localDaemon(ctx context.Context, ep *portainer.Endpoint) (string, error) {
	if h.DockerClientFactory == nil {
		return "", errCollectorOwner
	}
	d, err := h.DockerClientFactory.CreateClient(ep, "", nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = d.Close() }()
	info, err := d.Info(ctx)
	if err != nil || info.ID == "" {
		return "", errCollectorOwner
	}
	return info.ID, nil
}

func (h *Handler) hasLocalWriter(ctx context.Context, host string) bool {
	var eps []portainer.Endpoint
	if err := h.DataStore.ViewTx(func(tx dataservices.DataStoreTx) error {
		var err error
		eps, err = tx.Endpoint().Endpoints()
		return err
	}); err != nil {
		return true
	}
	for i := range eps {
		ep := &eps[i]
		if ep.Type != portainer.DockerEnvironment || !logEnvironmentSupported(ep) {
			continue
		}
		c, err := logexport.Read(h.DataStore, ep.ID)
		if err != nil {
			return true
		}
		if !slices.ContainsFunc(c.Rules, func(r logexport.Rule) bool { return r.EnabledBy != 0 }) {
			continue
		}
		// A registered environment already has its own daemon guard.
		reg, err := h.registration(ep.ID)
		if err != nil {
			return true
		}
		if reg.ContainerID != "" {
			continue
		}
		id, err := h.localDaemon(ctx, ep)
		if err != nil || id == host {
			return true
		}
	}
	return false
}
