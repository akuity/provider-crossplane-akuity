//go:build acc

package acceptance_test

import (
	"context"
	"testing"
	"time"

	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	corev1alpha1 "github.com/akuityio/provider-crossplane-akuity/apis/core/v1alpha1"
	"github.com/akuityio/provider-crossplane-akuity/internal/reason"
	crossplanetypes "github.com/akuityio/provider-crossplane-akuity/internal/types/generated/crossplane/v1alpha1"
)

func clusterMaintenanceModeTransitions(t *testing.T, h *harness) {
	ctx := t.Context()
	instanceID := h.sharedInstance(ctx, t)
	name := randomName("maint")
	expiry := time.Date(2030, 12, 31, 23, 59, 59, 0, time.UTC)

	cluster := &corev1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1alpha1.ClusterSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{ProviderConfigReference: providerConfigRef()},
			ForProvider: corev1alpha1.ClusterParameters{
				InstanceID: instanceID,
				Name:       name,
				Namespace:  "test",
				ClusterSpec: crossplanetypes.ClusterSpec{
					NamespaceScoped: new(true),
					Description:     "Maintenance mode transitions test",
					Data: crossplanetypes.ClusterData{
						Size:                  "small",
						MaintenanceMode:       new(true),
						MaintenanceModeExpiry: new(expiry.Format(time.RFC3339)),
					},
				},
			},
		},
	}
	maintenanceMode := func(want bool) func(ctx context.Context, c require.TestingT) {
		return func(ctx context.Context, c require.TestingT) {
			got, err := h.platform.GetCluster(ctx, instanceID, name)
			require.NoError(c, err)
			assert.Equal(c, want, got.GetData().GetMaintenanceMode())
			assert.Equal(c, got.GetId(), cluster.Status.AtProvider.ID)
			observed := cluster.Status.AtProvider.ClusterSpec.Data
			assert.Equal(c, new(want), observed.MaintenanceMode)
			if want {
				assert.Equal(c, new(expiry.Format(time.RFC3339)), observed.MaintenanceModeExpiry)
				require.NotNil(c, got.GetData().GetMaintenanceModeExpiry())
				assert.True(c, expiry.Equal(got.GetData().GetMaintenanceModeExpiry().AsTime()), "AKP maintenance expiry does not match")
			} else {
				assert.Nil(c, got.GetData().GetMaintenanceModeExpiry())
				assert.Nil(c, observed.MaintenanceModeExpiry)
			}
		}
	}
	// An omitted maintenanceMode leaves the platform's value alone, so turning it off needs an explicit false.
	setMaintenanceMode := func(mode bool, expiry *string) func() {
		return func() {
			cluster.Spec.ForProvider.ClusterSpec.Data.MaintenanceMode = new(mode)
			cluster.Spec.ForProvider.ClusterSpec.Data.MaintenanceModeExpiry = expiry
		}
	}

	h.create(ctx, t, cluster)
	h.settle(ctx, t, cluster, maintenanceMode(true))

	h.update(ctx, t, cluster, setMaintenanceMode(false, nil), maintenanceMode(false))
	h.update(ctx, t, cluster, setMaintenanceMode(true, new(expiry.Format(time.RFC3339))), maintenanceMode(true))

	h.deleteAndWait(ctx, t, cluster)
	require.NoError(t, eventually(ctx, func(ctx context.Context, c require.TestingT) {
		_, err := h.platform.GetCluster(ctx, instanceID, name)
		assert.True(c, reason.IsNotFound(err), "cluster still on the platform: %v", err)
	}))
}
