package jsonworkloads

import (
	"bytes"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
)

func TestWorkloads(t *testing.T) {
	workloads := Workloads()
	require.NotEmpty(t, workloads)
	names := make(map[string]bool)
	for _, workload := range workloads {
		t.Run(workload.Name, func(t *testing.T) {
			require.NotEmpty(t, workload.Name)
			require.False(t, names[workload.Name], "duplicate workload name")
			names[workload.Name] = true
			_, err := strictjson.Parse(workload.Input)
			require.Equal(t, workload.Valid, err == nil)
		})
	}
}

func TestWorkloadsReturnFreshInputs(t *testing.T) {
	original := Workloads()
	expected := slices.Clone(original)
	for i := range expected {
		expected[i].Input = bytes.Clone(expected[i].Input)
	}
	changed := Workloads()
	require.Equal(t, expected, changed)
	for i := range changed {
		changed[i].Name = "changed"
		changed[i].Valid = !changed[i].Valid
		if len(changed[i].Input) > 0 {
			changed[i].Input[0] ^= 0xff
		}
	}
	require.Equal(t, expected, original, "mutation must not change another caller's existing workload data")
	require.Equal(t, expected, Workloads(), "mutation must not change subsequent workload data")
}
