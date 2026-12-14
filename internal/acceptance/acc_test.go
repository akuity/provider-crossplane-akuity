//go:build acc

package acceptance_test

import "testing"

func TestAcc(t *testing.T) {
	h := start(t)
	for name, run := range map[string]func(*testing.T, *harness){
		"Instance_Basic":      instanceBasic,
		"KargoInstance_Basic": kargoInstanceBasic,
		// Cases sharing an instance also share its generation and API write counters.
		"ArgoCD": func(t *testing.T, h *harness) {
			t.Run("Cluster_MaintenanceModeTransitions", func(t *testing.T) { clusterMaintenanceModeTransitions(t, h) })
			t.Run("InstanceIpAllowList_Basic", func(t *testing.T) { instanceIPAllowListBasic(t, h) })
		},
		"Kargo": func(t *testing.T, h *harness) {
			t.Run("KargoAgent_Basic", func(t *testing.T) { kargoAgentBasic(t, h) })
			t.Run("KargoDefaultShardAgent_Basic", func(t *testing.T) { kargoDefaultShardAgentBasic(t, h) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(t, h)
		})
	}
}
