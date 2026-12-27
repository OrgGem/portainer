package runtimepolicy

import (
	"strings"

	"github.com/docker/docker/api/types/container"
)

// Covers uses the snapshot taken before the inventory read. A direct
// recreation may be between the old stop and the new start. Neither ID
// should receive concurrent controller writes during that handoff.
func (s DeploymentSnapshot) Covers(item container.Summary) bool {
	for _, target := range s.lifecycles {
		if target.ID != "" && item.ID == target.ID ||
			target.Stack != "" && target.Stack == item.Labels["com.docker.compose.project"] &&
				(target.Service == "" || target.Service == item.Labels["com.docker.compose.service"]) {
			return true
		}
		if target.Name != "" {
			for _, name := range item.Names {
				if strings.TrimPrefix(name, "/") == strings.TrimPrefix(target.Name, "/") {
					return true
				}
			}
		}
	}
	for _, plan := range s.plans {
		if plan.includes(item) {
			return true
		}
	}
	return false
}
