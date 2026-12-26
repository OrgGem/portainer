package runtimepolicy

import "github.com/docker/docker/api/types/container"

// Covers uses the snapshot taken before the inventory read. A direct
// recreation may be between the old stop and the new start. Neither ID
// should receive concurrent controller writes during that handoff.
func (s DeploymentSnapshot) Covers(item container.Summary) bool {
	for _, plan := range s.plans {
		if plan.includes(item) {
			return true
		}
	}
	return false
}
