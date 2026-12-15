package stacks

import (
	"sync"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/gitops/runs"
)

func (h *Handler) lockStackMutation(id portainer.StackID) func() { return runs.Lock(id) }

func (h *Handler) deployLock(id portainer.StackID) *sync.Mutex {
	v, _ := h.deployLocks.LoadOrStore(id, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func (h *Handler) tryLockStackDeploy(id portainer.StackID) (func(), bool) {
	mu := h.deployLock(id)
	if !mu.TryLock() {
		return nil, false
	}
	return mu.Unlock, true
}

func (h *Handler) isStackDeploying(id portainer.StackID) bool {
	mu := h.deployLock(id)
	if !mu.TryLock() {
		return true
	}
	mu.Unlock()
	return false
}
