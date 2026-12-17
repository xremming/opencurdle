package runner

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/xremming/opencurdle/internal/config"
)

func TestParsePlan(t *testing.T) {
	// The shape of "show -json" for a saved plan, from OpenTofu 1.13.
	const plan = `{
  "format_version": "1.2",
  "resource_changes": [
    {"address": "a.create", "mode": "managed", "change": {"actions": ["create"], "importing": null}},
    {"address": "a.update", "mode": "managed", "change": {"actions": ["update"]}},
    {"address": "a.noop", "mode": "managed", "change": {"actions": ["no-op"]}},
    {"address": "a.delete", "mode": "managed", "change": {"actions": ["delete"]}},
    {"address": "a.replace", "mode": "managed", "change": {"actions": ["delete", "create"]}},
    {"address": "a.replace_first", "mode": "managed", "change": {"actions": ["create", "delete"]}},
    {"address": "a.forget", "mode": "managed", "change": {"actions": ["forget"]}},
    {"address": "a.import", "mode": "managed", "change": {"actions": ["no-op"], "importing": {"id": "x"}}},
    {"address": "a.import_update", "mode": "managed", "change": {"actions": ["update"], "importing": {"id": "y"}}},
    {"address": "a.moved", "previous_address": "a.old", "mode": "managed", "change": {"actions": ["no-op"]}},
    {"address": "a.moved_update", "previous_address": "a.older", "mode": "managed", "change": {"actions": ["update"]}},
    {"address": "a.same", "previous_address": "a.same", "mode": "managed", "change": {"actions": ["no-op"]}},
    {"address": "data.a.read", "mode": "data", "change": {"actions": ["read"]}}
  ],
  "output_changes": {
    "new": {"actions": ["create"], "before": null, "after": "x"},
    "same": {"actions": ["no-op"], "before": "y", "after": "y"}
  }
}`

	got, err := parsePlan([]byte(plan))
	if err != nil {
		t.Fatal(err)
	}
	want := PlanChanges{
		Add: 1, Change: 3, Replace: 2, Destroy: 1, Forget: 1, Import: 2, Move: 2, Outputs: 1,
		Replaced:  []string{"a.replace", "a.replace_first"},
		Destroyed: []string{"a.delete"},
		Forgotten: []string{"a.forget"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("changes (-want +got):\n%s", diff)
	}

	// A plan that only moves a resource changes the state, so it has
	// changes, as "plan -detailed-exitcode" says.
	moveOnly, err := parsePlan([]byte(`{"resource_changes": [{"address": "a.new", "previous_address": "a.old", "mode": "managed", "change": {"actions": ["no-op"]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !moveOnly.Any() {
		t.Errorf("a plan with only a move has no changes: %+v", moveOnly)
	}

	// An action that a newer tool adds counts as a change rather than as
	// none.
	unknown, err := parsePlan([]byte(`{"resource_changes": [{"address": "a.b", "mode": "managed", "change": {"actions": ["transmogrify"]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(PlanChanges{Change: 1}, unknown); diff != "" {
		t.Errorf("unknown action (-want +got):\n%s", diff)
	}

	if _, err := parsePlan([]byte("not json")); err == nil {
		t.Error("expected an error for invalid JSON")
	}
}

func TestParseTerraformPlan(t *testing.T) {
	// "show -json" of Terraform 1.17.3 for a plan that creates a resource,
	// moves and updates another, and adds an output.
	const plan = `{
  "format_version": "1.2",
  "terraform_version": "1.17.3",
  "resource_changes": [
    {
      "address": "terraform_data.b",
      "previous_address": "terraform_data.a",
      "mode": "managed",
      "type": "terraform_data",
      "name": "b",
      "provider_name": "terraform.io/builtin/terraform",
      "change": {
        "actions": ["update"],
        "before": {"id": "a-id", "input": null, "output": null, "store": null, "triggers_replace": null},
        "after": {"id": "a-id", "input": "x", "store": null, "triggers_replace": null},
        "after_unknown": {"output": true},
        "before_sensitive": {},
        "after_sensitive": {}
      }
    },
    {
      "address": "terraform_data.new",
      "mode": "managed",
      "type": "terraform_data",
      "name": "new",
      "provider_name": "terraform.io/builtin/terraform",
      "change": {
        "actions": ["create"],
        "before": null,
        "after": {"input": null, "output": null, "store": null, "triggers_replace": null},
        "after_unknown": {"id": true},
        "before_sensitive": false,
        "after_sensitive": {}
      }
    }
  ],
  "output_changes": {
    "o": {
      "actions": ["create"],
      "before": null,
      "after": "v",
      "after_unknown": false,
      "before_sensitive": false,
      "after_sensitive": false
    }
  }
}`

	got, err := parsePlan([]byte(plan))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(PlanChanges{Add: 1, Change: 1, Move: 1, Outputs: 1}, got); diff != "" {
		t.Errorf("changes (-want +got):\n%s", diff)
	}
}

func TestMarkWaits(t *testing.T) {
	inst := func(id string, needs ...string) *config.Instance {
		return &config.Instance{ID: id, Needs: needs}
	}
	results := []*PlanResult{
		{Instance: inst("dev/network"), Status: Planned, Changes: PlanChanges{Change: 1}},
		{Instance: inst("dev/quiet"), Status: Planned},
		// A plan without changes still waits for a changed dependency, and
		// passes the wait on to what needs it.
		{Instance: inst("dev/database", "dev/network"), Status: Planned},
		{Instance: inst("dev/api", "dev/database", "dev/quiet", "dev/elsewhere"), Status: Planned},
		{Instance: inst("dev/broken"), Status: PlanFailed},
		{Instance: inst("dev/web", "dev/broken"), Status: NotPlanned},
		{Instance: inst("dev/calm", "dev/quiet"), Status: Planned},
	}
	markWaits(results)

	got := map[string][]string{}
	for _, r := range results {
		if len(r.WaitsFor) > 0 {
			got[r.Instance.ID] = r.WaitsFor
		}
	}
	want := map[string][]string{
		"dev/database": {"dev/network"},
		"dev/api":      {"dev/database"},
		"dev/web":      {"dev/broken"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("waits (-want +got):\n%s", diff)
	}
}
