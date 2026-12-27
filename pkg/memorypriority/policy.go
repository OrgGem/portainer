// Package memorypriority defines the shared Server and Agent memory stop policy.
// The order is most important first. A smaller index wins within a tier.
package memorypriority

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type Policy struct {
	Mode                  string     `json:"mode" binding:"required"`
	ThresholdsMiB         Thresholds `json:"thresholdsMiB" binding:"required"`
	RecoveryStableSeconds int        `json:"recoveryStableSeconds" binding:"required"`
	KeepOrder             []Rule     `json:"keepOrder" binding:"required"`
}

type Thresholds struct {
	Standard     int64 `json:"standard" binding:"required"`
	Priority     int64 `json:"priority" binding:"required"`
	LastResort   int64 `json:"lastResort" binding:"required"`
	RecoverAbove int64 `json:"recoverAbove" binding:"required"`
}

type Rule struct {
	Target     Target `json:"target" binding:"required"`
	Tier       string `json:"tier" binding:"required"`
	MinRunning int    `json:"minRunning" binding:"required"`
}

// The last replica may only be stopped when the administrator explicitly
// sets the floor to zero. Missing and null values must not grant permission.
func (r *Rule) UnmarshalJSON(data []byte) error {
	var in struct {
		Target     Target `json:"target"`
		Tier       string `json:"tier"`
		MinRunning *int   `json:"minRunning"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return err
	}
	if in.MinRunning == nil {
		return errors.New("set an explicit minimum running replica count")
	}
	*r = Rule{Target: in.Target, Tier: in.Tier, MinRunning: *in.MinRunning}
	return nil
}

type Target struct {
	Scope string `json:"scope" binding:"required"`
	Value string `json:"value" binding:"required"`
}

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func (p Policy) Validate() error {
	if p.Mode != "observe" && p.Mode != "enforce" {
		return errors.New("choose observe or enforce for memory protection")
	}
	t := p.ThresholdsMiB
	if t.LastResort < 1 || t.LastResort >= t.Priority || t.Priority >= t.Standard || t.Standard >= t.RecoverAbove || t.RecoverAbove > 1<<30 {
		return errors.New("RAM thresholds in MiB must increase from last resort to priority, standard and recovery")
	}
	if p.RecoveryStableSeconds < 30 || p.RecoveryStableSeconds > 3600 {
		return errors.New("set recovery stability between 30 and 3600 seconds")
	}
	if len(p.KeepOrder) > 100 || p.Mode == "enforce" && len(p.KeepOrder) == 0 {
		return errors.New("provide at most 100 memory rules and at least one before enforcing")
	}
	seen := map[Target]bool{}
	lastTier := 0
	for i, r := range p.KeepOrder {
		a, b, pair := strings.Cut(r.Target.Value, "/")
		if len(r.Target.Value) > 255 || !validName.MatchString(a) || pair && !validName.MatchString(b) || pair != (r.Target.Scope == "service") || r.specificity() == 0 || seen[r.Target] {
			return fmt.Errorf("memory rule %d needs a unique exact container, project/service or stack", i+1)
		}
		seen[r.Target] = true
		tier := map[string]int{"locked": 1, "lastResort": 2, "priority": 3, "standard": 4}[r.Tier]
		if tier == 0 || tier < lastTier {
			return errors.New("sort memory rules from always keep to last resort, priority and standard")
		}
		lastTier = tier
		if r.MinRunning < 0 || r.MinRunning > 1000 || r.Target.Scope == "container" && r.MinRunning > 1 {
			return fmt.Errorf("invalid minimum running replicas for memory rule %d", i+1)
		}
	}
	return nil
}

func (p Policy) ValidateHost(totalMiB int64) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if p.ThresholdsMiB.RecoverAbove >= totalMiB {
		return errors.New("memory recovery threshold must be below host RAM")
	}
	return nil
}

func (r Rule) specificity() int {
	switch r.Target.Scope {
	case "container":
		return 3
	case "service":
		return 2
	case "stack":
		return 1
	}
	return 0
}

func (r Rule) Matches(name, stack, service string) bool {
	switch r.Target.Scope {
	case "container":
		return r.Target.Value == strings.TrimPrefix(name, "/")
	case "service":
		return stack != "" && service != "" && r.Target.Value == stack+"/"+service
	case "stack":
		return stack != "" && r.Target.Value == stack
	}
	return false
}

// Match gives a lock precedence over any more specific stop permission.
func (p Policy) Match(name, stack, service string) (Rule, int, bool) {
	var best Rule
	index := -1
	for i, r := range p.KeepOrder {
		if !r.Matches(name, stack, service) {
			continue
		}
		if r.Tier == "locked" {
			return r, i, true
		}
		if r.specificity() > best.specificity() {
			best, index = r, i
		}
	}
	return best, index, index >= 0
}

func (p Policy) Eligible(tier string, availableMiB int64) bool {
	if availableMiB < 0 {
		return false
	}
	switch tier {
	case "standard":
		return availableMiB <= p.ThresholdsMiB.Standard
	case "priority":
		return availableMiB <= p.ThresholdsMiB.Priority
	case "lastResort":
		return availableMiB <= p.ThresholdsMiB.LastResort
	}
	return false
}
