package adaptive

import (
	"time"

	"github.com/portainer/portainer/api/docker/runtimepolicy"
)

type Sample struct {
	pageSize     int       // Base page size in bytes on the sampled Linux kernel.
	MemoryPSI    *float64  `json:"memoryPSI,omitempty"`
	OOMKills     uint64    `json:"oomKills,omitempty"`
	At           time.Time `json:"at"`
	CPU          float64   `json:"cpu"`
	Memory       float64   `json:"memory"`
	AvailableMiB int64     `json:"availableMiB"`
	Pressure     string    `json:"pressure"` // normal, elevated, high, critical, unavailable
}
type Limits struct {
	NanoCPUs          int64 `json:"nanoCPUs"`
	CPUQuota          int64 `json:"cpuQuota"`
	CPUPeriod         int64 `json:"cpuPeriod"`
	CPUShares         int64 `json:"cpuShares"`
	Memory            int64 `json:"memory"`
	MemorySwap        int64 `json:"memorySwap"`
	MemoryReservation int64 `json:"memoryReservation"`
}
type Workload struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Stack        string `json:"stack"`
	Service      string `json:"service"`
	Priority     string `json:"priority"`
	Managed      bool   `json:"managed"`
	Adopted      bool   `json:"adopted"`
	OriginalCPU  int64  `json:"originalCPU"`  // Nanocores before the first adjustment, zero if unlimited.
	ProtectedCPU int64  `json:"protectedCPU"` // Finite CPU ceiling for recovery, in nanocores.
	Current      Limits `json:"current"`
	Proposed     Limits `json:"proposed"`
	Reason       string `json:"reason"`
}
type Event struct {
	At      time.Time `json:"at"`
	Name    string    `json:"name"`
	Action  string    `json:"action"`
	Message string    `json:"message"`
}
type RecoveryStatus struct {
	StopPending      bool   `json:"stopPending,omitempty"`
	HandoffPending   bool   `json:"handoffPending,omitempty"`
	Name             string `json:"name" binding:"required"`
	OriginalID       string `json:"originalId" binding:"required"`
	ReplacementID    string `json:"replacementId,omitempty"`
	Reason           string `json:"reason" binding:"required"`
	BlocksAdmissions bool   `json:"blocksAdmissions" binding:"required"`
}

type Status struct {
	Effective        *EffectivePolicy             `json:"effective,omitempty"`
	MemoryProtection *MemoryStatus                `json:"memoryProtection,omitempty"`
	Recoveries       []RecoveryStatus             `json:"recoveries"`
	RollbackPending  bool                         `json:"rollbackPending"`
	Policy           runtimepolicy.AdaptivePolicy `json:"policy"`
	Revision         int64                        `json:"revision"`
	OwnerID          int                          `json:"ownerId"`
	Supported        bool                         `json:"supported"`
	Message          string                       `json:"message"`
	Sample           Sample                       `json:"sample"`
	Workloads        []Workload                   `json:"workloads"`
	History          []Event                      `json:"history"`
	CanRollback      bool                         `json:"canRollback"`
}

type Change struct {
	PreserveOverrides    bool                         `json:"-"`
	MemoryInventoryToken string                       `json:"memoryInventoryToken,omitempty"`
	ReleaseID            string                       `json:"releaseId,omitempty"`
	Revision             int64                        `json:"revision" binding:"required" minimum:"0"`
	Policy               runtimepolicy.AdaptivePolicy `json:"policy,omitempty"`
}

type Rollback struct {
	Revision int64 `json:"revision" binding:"required" minimum:"0"`
}
