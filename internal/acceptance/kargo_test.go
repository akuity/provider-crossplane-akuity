//go:build acc

package acceptance_test

import (
	"context"
	"testing"

	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1alpha1 "github.com/akuityio/provider-crossplane-akuity/apis/core/v1alpha1"
	"github.com/akuityio/provider-crossplane-akuity/internal/reason"
	crossplanetypes "github.com/akuityio/provider-crossplane-akuity/internal/types/generated/crossplane/v1alpha1"
)

func kargoInstanceBasic(t *testing.T, h *harness) {
	ctx := t.Context()
	name := randomName("kargo")
	inst := newKargoInstance(t, name)
	inst.Spec.ForProvider.Kargo.Description = "Created"
	description := func(want string) func(ctx context.Context, c require.TestingT) {
		return func(ctx context.Context, c require.TestingT) {
			got, err := h.platform.GetKargoInstance(ctx, name)
			require.NoError(c, err)
			assert.Equal(c, want, got.GetDescription())
			assert.Equal(c, want, inst.Status.AtProvider.Kargo.Description)
			assert.Equal(c, got.GetId(), inst.Status.AtProvider.ID)
		}
	}

	h.create(ctx, t, inst)
	h.settle(ctx, t, inst, description("Created"))
	h.update(ctx, t, inst, func() { inst.Spec.ForProvider.Kargo.Description = "Updated" }, description("Updated"))

	h.deleteAndWait(ctx, t, inst)
	require.NoError(t, eventually(ctx, func(ctx context.Context, c require.TestingT) {
		_, err := h.platform.GetKargoInstance(ctx, name)
		assert.True(c, reason.IsNotFound(err), "Kargo instance still on the platform: %v", err)
	}))
}

// newKargoAgent returns a self-hosted agent on the shared Kargo instance that is registered but not installed.
func newKargoAgent(ctx context.Context, t *testing.T, h *harness, name string) *corev1alpha1.KargoAgent {
	t.Helper()
	return &corev1alpha1.KargoAgent{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1alpha1.KargoAgentSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{ProviderConfigReference: providerConfigRef()},
			ForProvider: corev1alpha1.KargoAgentParameters{
				KargoInstanceID: h.sharedKargoInstance(ctx, t),
				Name:            name,
				Namespace:       "test",
				KargoAgentSpec: crossplanetypes.KargoAgentSpec{
					Description: "Created",
					Data: crossplanetypes.KargoAgentData{
						Size:          "small",
						AkuityManaged: new(false),
					},
				},
			},
		},
	}
}

func kargoAgentBasic(t *testing.T, h *harness) {
	ctx := t.Context()
	kargoID := h.sharedKargoInstance(ctx, t)
	name := randomName("agent")
	agent := newKargoAgent(ctx, t, h, name)
	description := func(want string) func(ctx context.Context, c require.TestingT) {
		return func(ctx context.Context, c require.TestingT) {
			got, err := h.platform.GetKargoInstanceAgent(ctx, kargoID, name)
			require.NoError(c, err)
			assert.Equal(c, want, got.GetDescription())
			assert.Equal(c, want, agent.Status.AtProvider.KargoAgentSpec.Description)
			assert.Equal(c, got.GetId(), agent.Status.AtProvider.ID)
		}
	}

	h.create(ctx, t, agent)
	h.settle(ctx, t, agent, description("Created"))
	h.update(ctx, t, agent, func() { agent.Spec.ForProvider.KargoAgentSpec.Description = "Updated" }, description("Updated"))

	h.deleteAndWait(ctx, t, agent)
	require.NoError(t, eventually(ctx, func(ctx context.Context, c require.TestingT) {
		_, err := h.platform.GetKargoInstanceAgent(ctx, kargoID, name)
		assert.True(c, reason.IsNotFound(err), "Kargo agent still on the platform: %v", err)
	}))
}

func kargoDefaultShardAgentBasic(t *testing.T, h *harness) {
	ctx := t.Context()
	kargoID := h.sharedKargoInstance(ctx, t)
	first := newKargoAgent(ctx, t, h, randomName("shard"))
	second := newKargoAgent(ctx, t, h, randomName("shard"))
	agents := []*corev1alpha1.KargoAgent{first, second}
	for _, agent := range agents {
		h.create(ctx, t, agent)
	}
	require.NoError(t, eventually(ctx, func(ctx context.Context, c require.TestingT) {
		for _, agent := range agents {
			require.NoError(c, h.kube.Get(ctx, client.ObjectKeyFromObject(agent), agent))
			synced := agent.GetCondition(xpv2.TypeSynced)
			assert.Equal(c, corev1.ConditionTrue, synced.Status)
			assert.Equal(c, agent.GetGeneration(), synced.ObservedGeneration)
			assert.NotEmpty(c, agent.Status.AtProvider.ID)
		}
	}), "default shard agents are not synced with IDs")

	// Created after the agents, so the cleanup clears the default before it deletes them.
	shard := &corev1alpha1.KargoDefaultShardAgent{
		ObjectMeta: metav1.ObjectMeta{Name: randomName("shard")},
		Spec: corev1alpha1.KargoDefaultShardAgentSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{ProviderConfigReference: providerConfigRef()},
			ForProvider: corev1alpha1.KargoDefaultShardAgentParameters{
				KargoInstanceID: kargoID,
				AgentName:       first.Spec.ForProvider.Name,
			},
		},
	}
	onPlatform := func(ctx context.Context, c require.TestingT) string {
		got, err := h.platform.GetKargoInstanceByID(ctx, kargoID)
		require.NoError(c, err)
		return got.GetSpec().GetDefaultShardAgent()
	}
	defaultAgent := func(want *corev1alpha1.KargoAgent) func(ctx context.Context, c require.TestingT) {
		return func(ctx context.Context, c require.TestingT) {
			assert.Equal(c, want.Status.AtProvider.ID, onPlatform(ctx, c))
			assert.Equal(c, want.Spec.ForProvider.Name, shard.Status.AtProvider.AgentName)
			assert.Equal(c, kargoID, shard.Status.AtProvider.KargoInstanceID)
		}
	}

	h.create(ctx, t, shard)
	h.settle(ctx, t, shard, defaultAgent(first))
	h.update(ctx, t, shard, func() { shard.Spec.ForProvider.AgentName = second.Spec.ForProvider.Name }, defaultAgent(second))

	h.deleteAndWait(ctx, t, shard)
	require.NoError(t, eventually(ctx, func(ctx context.Context, c require.TestingT) {
		assert.Empty(c, onPlatform(ctx, c))
	}), "the default shard agent is still set on the platform")
}
