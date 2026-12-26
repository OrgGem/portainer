package docker

import (
	"errors"
	"slices"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/dataservices/resourcecontrol"
	"github.com/portainer/portainer/api/dataservices/webhook"
)

// TransferRecreatedContainer is called only after confirming the identity of
// the replacement. Replay after a lost response or a Server restart must not
// duplicate a control, reassign a different environment's webhook, or change
// permissions on a stopped predecessor that could not be removed.
func TransferRecreatedContainer(db portainer.Connection, endpointID portainer.EndpointID, oldID, newID string) error {
	if endpointID <= 0 || oldID == "" || newID == "" || oldID == newID {
		return errors.New("invalid container handoff")
	}
	return db.UpdateTx(func(tx portainer.Transaction) error {
		controls := resourcecontrol.ServiceTx{BaseDataServiceTx: dataservices.BaseDataServiceTx[portainer.ResourceControl, portainer.ResourceControlID]{
			Bucket: resourcecontrol.BucketName, Connection: db, Tx: tx,
		}}
		hooks := dataservices.BaseDataServiceTx[portainer.Webhook, portainer.WebhookID]{
			Bucket: webhook.BucketName, Connection: db, Tx: tx,
		}

		// The source may be a stack's subresource. Extend the parent in
		// place, never clone the entire stack as a container control.
		src, err := controls.ResourceControlByResourceIDAndType(oldID, portainer.ContainerResourceControl)
		if err != nil {
			return err
		}
		if src != nil {
			dst, err := controls.ResourceControlByResourceIDAndType(newID, portainer.ContainerResourceControl)
			if err != nil {
				return err
			}
			if dst == nil {
				if src.Type == portainer.ContainerResourceControl && src.ResourceID == oldID {
					src.ResourceID = newID
					if err := controls.Create(src); err != nil {
						return err
					}
				} else if slices.Contains(src.SubResourceIDs, oldID) {
					src.SubResourceIDs = append(src.SubResourceIDs, newID)
					if err := controls.Update(src.ID, src); err != nil {
						return err
					}
				}
			}
		}

		matched, err := hooks.ReadAll(func(h portainer.Webhook) bool {
			return h.EndpointID == endpointID && (h.ResourceID == oldID || h.ResourceID == newID)
		})
		if err != nil {
			return err
		}
		var hasSource, hasTarget bool
		for _, h := range matched {
			hasSource = hasSource || h.ResourceID == oldID
			hasTarget = hasTarget || h.ResourceID == newID
		}
		if hasSource && hasTarget {
			return errors.New("both container IDs already have webhooks")
		}
		for _, h := range matched {
			if h.ResourceID == oldID {
				h.ResourceID = newID
				if err := hooks.Update(h.ID, &h); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
