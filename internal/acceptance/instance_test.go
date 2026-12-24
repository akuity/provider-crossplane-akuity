//go:build acc

package acceptance_test

import (
	"context"
	"testing"

	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	corev1alpha1 "github.com/akuityio/provider-crossplane-akuity/apis/core/v1alpha1"
	"github.com/akuityio/provider-crossplane-akuity/internal/reason"
	crossplanetypes "github.com/akuityio/provider-crossplane-akuity/internal/types/generated/crossplane/v1alpha1"
)

func instanceBasic(t *testing.T, h *harness) {
	ctx := t.Context()
	name := randomName("inst")
	inst := newInstance(t, name)
	inst.Spec.ForProvider.ArgoCD.Spec.Description = "Created"
	description := func(want string) func(ctx context.Context, c require.TestingT) {
		return func(ctx context.Context, c require.TestingT) {
			got, err := h.platform.GetInstance(ctx, name)
			require.NoError(c, err)
			assert.Equal(c, want, got.GetDescription())
			assert.Equal(c, want, inst.Status.AtProvider.ArgoCD.Spec.Description)
			assert.Equal(c, got.GetId(), inst.Status.AtProvider.ID)
		}
	}

	h.create(ctx, t, inst)
	h.settle(ctx, t, inst, description("Created"))
	h.update(ctx, t, inst, func() { inst.Spec.ForProvider.ArgoCD.Spec.Description = "Updated" }, description("Updated"))

	h.deleteAndWait(ctx, t, inst)
	require.NoError(t, eventually(ctx, func(ctx context.Context, c require.TestingT) {
		_, err := h.platform.GetInstance(ctx, name)
		assert.True(c, reason.IsNotFound(err), "instance still on the platform: %v", err)
	}))
}

func instanceIPAllowListBasic(t *testing.T, h *harness) {
	ctx := t.Context()
	instanceID := h.sharedInstance(ctx, t)
	office := &crossplanetypes.IPAllowListEntry{Ip: "10.0.0.0/24", Description: "office"}
	bastion := &crossplanetypes.IPAllowListEntry{Ip: "1.2.3.4", Description: "bastion"}

	list := &corev1alpha1.InstanceIpAllowList{
		ObjectMeta: metav1.ObjectMeta{Name: randomName("allow")},
		Spec: corev1alpha1.InstanceIpAllowListSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{ProviderConfigReference: providerConfigRef()},
			ForProvider: corev1alpha1.InstanceIpAllowListParameters{
				InstanceID: instanceID,
				AllowList:  []*crossplanetypes.IPAllowListEntry{office},
			},
		},
	}
	onPlatform := func(ctx context.Context, c require.TestingT) []*crossplanetypes.IPAllowListEntry {
		got, err := h.platform.GetInstanceByID(ctx, instanceID)
		require.NoError(c, err)
		entries := []*crossplanetypes.IPAllowListEntry{}
		for _, e := range got.GetSpec().GetIpAllowList() {
			entries = append(entries, &crossplanetypes.IPAllowListEntry{Ip: e.GetIp(), Description: e.GetDescription()})
		}
		return entries
	}
	allowList := func(want ...*crossplanetypes.IPAllowListEntry) func(ctx context.Context, c require.TestingT) {
		return func(ctx context.Context, c require.TestingT) {
			assert.Equal(c, want, onPlatform(ctx, c))
			assert.Equal(c, want, list.Status.AtProvider.AllowList)
			assert.Equal(c, instanceID, list.Status.AtProvider.InstanceID)
		}
	}

	h.create(ctx, t, list)
	h.settle(ctx, t, list, allowList(office))
	h.update(ctx, t, list, func() {
		list.Spec.ForProvider.AllowList = []*crossplanetypes.IPAllowListEntry{office, bastion}
	}, allowList(office, bastion))

	h.deleteAndWait(ctx, t, list)
	require.NoError(t, eventually(ctx, func(ctx context.Context, c require.TestingT) {
		assert.Empty(c, onPlatform(ctx, c))
	}), "the allow list is still on the platform")
}
