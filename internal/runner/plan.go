package runner

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/xremming/opencurdle/internal/config"
)

// PlanStatus says how far planning a stack instance got.
type PlanStatus string

const (
	// Planned means that the plan succeeded and Changes describes it.
	Planned PlanStatus = "planned"

	// PlanFailed means that init, plan or reading the plan failed.
	PlanFailed PlanStatus = "failed"

	// NotPlanned means that the run stopped before the instance.
	NotPlanned PlanStatus = "not_planned"
)

// PlanResult is the outcome of planning one stack instance.
type PlanResult struct {
	Instance *config.Instance
	Status   PlanStatus

	// Err is why the instance failed.
	Err error

	// Changes is what the plan would do. It is empty unless Status is
	// Planned.
	Changes PlanChanges

	// Text is the plan as OpenTofu shows it to people, without colors. It is
	// only read when Options.PlanText is set and the plan has changes.
	Text string

	// WaitsFor lists the instances in Needs, planned in the same run, whose
	// changes are not applied yet: they have changes, failed, were not
	// planned, or wait for others themselves. OpenTofu plans each stack
	// against the current state of the stacks it needs, so this instance's
	// plan may change once those are applied.
	WaitsFor []string
}

// Pending reports whether applying the instance could change what the
// instances that need it see: its plan has changes, or it is not known.
func (r *PlanResult) Pending() bool {
	return r.Status != Planned || r.Changes.Any()
}

// PlanChanges counts the changes of a plan, by kind.
type PlanChanges struct {
	Add, Change, Replace, Destroy, Forget, Import int

	// Move counts the resources that move to a new address, whatever else
	// happens to them. Applying a move rewrites the state, so it is a
	// change even when nothing else about the resource is.
	Move int

	// Outputs counts the root module outputs that change.
	Outputs int

	// Replaced, Destroyed and Forgotten list the addresses of the resources
	// with those changes, which are the ones a reviewer has to look at.
	Replaced, Destroyed, Forgotten []string
}

// Any reports whether the plan changes anything.
func (c PlanChanges) Any() bool {
	return c.Add+c.Change+c.Replace+c.Destroy+c.Forget+c.Import+c.Move+c.Outputs > 0
}

// planJSON is the part of "show -json <plan>" that a summary needs. OpenTofu
// and Terraform write the same format.
type planJSON struct {
	ResourceChanges []struct {
		Address         string     `json:"address"`
		PreviousAddress string     `json:"previous_address"`
		Mode            string     `json:"mode"`
		Change          changeJSON `json:"change"`
	} `json:"resource_changes"`
	OutputChanges map[string]changeJSON `json:"output_changes"`
}

type changeJSON struct {
	Actions   []string        `json:"actions"`
	Importing json.RawMessage `json:"importing"`
}

// parsePlan counts the changes in the JSON form of a plan.
func parsePlan(data []byte) (PlanChanges, error) {
	var plan planJSON
	if err := json.Unmarshal(data, &plan); err != nil {
		return PlanChanges{}, fmt.Errorf("reading the plan as JSON: %w", err)
	}

	var c PlanChanges
	for _, rc := range plan.ResourceChanges {
		// Data sources are only read, which changes nothing.
		if rc.Mode != "managed" {
			continue
		}
		if len(rc.Change.Importing) > 0 && string(rc.Change.Importing) != "null" {
			c.Import++
		}
		if rc.PreviousAddress != "" && rc.PreviousAddress != rc.Address {
			c.Move++
		}
		actions := rc.Change.Actions
		switch {
		case slices.Equal(actions, []string{"create"}):
			c.Add++
		case slices.Equal(actions, []string{"update"}):
			c.Change++
		case slices.Equal(actions, []string{"delete"}):
			c.Destroy++
			c.Destroyed = append(c.Destroyed, rc.Address)
		case slices.Equal(actions, []string{"forget"}):
			c.Forget++
			c.Forgotten = append(c.Forgotten, rc.Address)
		// Any other combination with a delete deletes the object and
		// creates it again, in either order; the format promises that a
		// scan for "delete" finds every deletion.
		case slices.Contains(actions, "delete"):
			c.Replace++
			c.Replaced = append(c.Replaced, rc.Address)
		// An action that a newer tool added does something, and a summary
		// that calls it no change would hide it from a reviewer and from
		// --detailed-exitcode.
		case !slices.Equal(actions, []string{"no-op"}) && !slices.Equal(actions, []string{"read"}):
			c.Change++
		}
	}
	for _, oc := range plan.OutputChanges {
		if !slices.Equal(oc.Actions, []string{"no-op"}) {
			c.Outputs++
		}
	}

	return c, nil
}

// markWaits fills in WaitsFor. Results are in run order, so every instance
// comes after the instances it needs.
func markWaits(results []*PlanResult) {
	byID := map[string]*PlanResult{}
	for _, r := range results {
		byID[r.Instance.ID] = r
	}
	for _, r := range results {
		for _, id := range r.Instance.Needs {
			needed := byID[id]
			if needed != nil && (needed.Pending() || len(needed.WaitsFor) > 0) {
				r.WaitsFor = append(r.WaitsFor, id)
			}
		}
	}
}
