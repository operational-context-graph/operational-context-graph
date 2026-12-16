package jsonworkloads

import (
	"bytes"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
)

func TestWorkloads(t *testing.T) {
	// Load the workload catalog and track names across its cases.
	workloads := Workloads()
	require.NotEmpty(t, workloads)
	names := make(map[string]bool)
	for _, workload := range workloads {
		t.Run(workload.Name, func(t *testing.T) {
			// Require a usable, unique name so failures identify one workload unambiguously.
			require.NotEmpty(t, workload.Name)
			require.False(t, names[workload.Name], "duplicate workload name")
			names[workload.Name] = true
			// Confirm the production parser agrees with the workload's declared validity.
			_, err := strictjson.Parse(workload.Input)
			require.Equal(t, workload.Valid, err == nil)
		})
	}
}

func TestWorkloadsReturnFreshInputs(t *testing.T) {
	// Deep-copy the initial inputs to retain an independent baseline for later comparisons.
	original := Workloads()
	expected := slices.Clone(original)
	for i := range expected {
		expected[i].Input = bytes.Clone(expected[i].Input)
	}
	// Mutate another caller's metadata and byte slices after confirming the initial values match.
	changed := Workloads()
	require.Equal(t, expected, changed)
	for i := range changed {
		changed[i].Name = "changed"
		changed[i].Valid = !changed[i].Valid
		if len(changed[i].Input) > 0 {
			changed[i].Input[0] ^= 0xff
		}
	}
	// Neither existing callers nor future callers may observe another caller's mutations.
	require.Equal(t, expected, original, "mutation must not change another caller's existing workload data")
	require.Equal(t, expected, Workloads(), "mutation must not change subsequent workload data")
}
