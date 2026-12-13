package stacks

import (
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/gitops/runs"
)

func (h *Handler) lockStackMutation(id portainer.StackID) func() { return runs.Lock(id) }
