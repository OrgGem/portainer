package resourcecontrols

import (
	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/pkg/authorization"
	httperror "github.com/portainer/portainer/pkg/libhttp/error"
	"strconv"
	"strings"
)

// Resource controls without an endpoint are never interpreted as a grant in
// an enforced domain. Stack controls do have an unambiguous endpoint prefix.
func checkLegacyControl(tx dataservices.DataStoreTx, rc *p.ResourceControl) error {
	if rc.Type != p.StackResourceControl {
		return nil
	}
	prefix, _, ok := strings.Cut(rc.ResourceID, "_")
	id, err := strconv.Atoi(prefix)
	if !ok || err != nil || id <= 0 {
		return nil
	}
	d, _, err := authorization.ReadAccessDomain(tx, p.EndpointID(id))
	if err != nil {
		return err
	}
	if d != nil && d.Mode == "enforced" {
		return httperror.Conflict("Stack access is managed in Access control", nil)
	}
	return nil
}
