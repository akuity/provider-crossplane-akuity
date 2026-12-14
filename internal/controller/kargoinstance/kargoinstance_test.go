/*
Copyright 2026 The Crossplane Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package kargoinstance

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	runtime "k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargov1 "github.com/akuity/api-client-go/pkg/api/gen/kargo/v1"
	orgcv1 "github.com/akuity/api-client-go/pkg/api/gen/organization/v1"
	mcpv1 "github.com/akuity/api-client-go/pkg/api/gen/types/mcp/v1"
	health "github.com/akuity/api-client-go/pkg/api/gen/types/status/health/v1"
	"github.com/akuityio/provider-crossplane-akuity/apis/core/v1alpha1"
	mockclient "github.com/akuityio/provider-crossplane-akuity/internal/clients/akuity/mock"
	"github.com/akuityio/provider-crossplane-akuity/internal/controller/base"
	"github.com/akuityio/provider-crossplane-akuity/internal/reason"
	crossplanetypes "github.com/akuityio/provider-crossplane-akuity/internal/types/generated/crossplane/v1alpha1"
)

// provisioningWaitErr synthesizes the gRPC error shape the Akuity
// gateway returns while a target resource is still being provisioned.
// reason.IsProvisioningWait keys off codes.InvalidArgument + the
// "still being provisioned" substring.
func provisioningWaitErr() error {
	return grpcstatus.Error(codes.InvalidArgument, "instance still being provisioned")
}

func newKI() *v1alpha1.KargoInstance {
	ki := &v1alpha1.KargoInstance{
		ObjectMeta: metav1.ObjectMeta{Name: "ki", Namespace: "ns"},
		Spec: v1alpha1.KargoInstanceSpec{
			ForProvider: v1alpha1.KargoInstanceParameters{
				Name:  "ki",
				Kargo: crossplanetypes.KargoSpec{Version: "v1.0.0"},
			},
		},
	}
	// Pre-stash the canonical workspace ID so apply() short-circuits the
	// ListWorkspaces resolution path. Tests that exercise the resolution
	// path itself clear this field explicitly.
	ki.Status.AtProvider.Workspace = "ws-cached"
	return ki
}

func newExt(t *testing.T) (*external, *mockclient.MockClient) {
	t.Helper()
	mc := mockclient.NewMockClient(gomock.NewController(t))
	return &external{ExternalClient: base.ExternalClient{Client: mc, Logger: logging.NewNopLogger()}}, mc
}

func TestObserve_NoExternalName(t *testing.T) {
	e, _ := newExt(t)
	obs, err := e.Observe(context.Background(), newKI())
	require.NoError(t, err)
	assert.False(t, obs.ResourceExists)
}

func TestObserve_NotFound(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(nil, reason.AsNotFound(errors.New("no"))).Times(1)
	obs, err := e.Observe(context.Background(), ki)
	require.NoError(t, err)
	assert.False(t, obs.ResourceExists)
}

func TestObserve_Available(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
		Id:           "id-1",
		Name:         "ki",
		Version:      "v1.0.0",
		HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil).Times(1)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
		Return(&kargov1.ExportKargoInstanceResponse{}, nil).Times(1)

	obs, err := e.Observe(context.Background(), ki)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	assert.Equal(t, "id-1", ki.Status.AtProvider.ID)
}

func TestObserve_ExportedKargoPropagatesToAtProvider(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	ki.Spec.ForProvider.Kargo.Description = "from-export"
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
		Id:           "id-1",
		Name:         "ki",
		Description:  "from-get",
		Version:      "v1.0.0",
		HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil).Times(1)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
		Return(&kargov1.ExportKargoInstanceResponse{
			Kargo: mustKargoStruct(t, map[string]any{
				"description": "from-export",
				"version":     "v1.0.0",
			}),
		}, nil).Times(1)

	obs, err := e.Observe(context.Background(), ki)
	require.NoError(t, err)
	assert.True(t, obs.ResourceUpToDate)
	assert.Equal(t, "from-export", ki.Status.AtProvider.Kargo.Description)
}

func TestObserve_ExportFailureFallsBackToGet(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	ki.Spec.ForProvider.Kargo.Description = "from-get"
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
		Id:           "id-1",
		Name:         "ki",
		Description:  "from-get",
		Version:      "v1.0.0",
		HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil).Times(1)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
		Return(nil, errors.New("export down")).Times(1)

	obs, err := e.Observe(context.Background(), ki)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	assert.True(t, obs.ResourceUpToDate)
	assert.Equal(t, "from-get", ki.Status.AtProvider.Kargo.Description)
}

func TestCreate_Apply(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	_, err := e.Create(context.Background(), ki)
	require.NoError(t, err)
	assert.Equal(t, "ki", meta.GetExternalName(ki))
}

func TestDelete_CallsDelete(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().DeleteKargoInstance(gomock.Any(), "ki").Return(nil).Times(1)
	_, err := e.Delete(context.Background(), ki)
	require.NoError(t, err)
}

func mustCMStruct(t *testing.T, data map[string]string) *structpb.Struct {
	t.Helper()
	cmData := make(map[string]any, len(data))
	for k, v := range data {
		cmData[k] = v
	}
	pb, err := structpb.NewStruct(map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": "kargo-cm"},
		"data":       cmData,
	})
	require.NoError(t, err)
	return pb
}

func mustKargoStruct(t *testing.T, spec map[string]any) *structpb.Struct {
	t.Helper()
	pb, err := structpb.NewStruct(map[string]any{
		"apiVersion": "kargo.akuity.io/v1alpha1",
		"kind":       "Kargo",
		"metadata":   map[string]any{"name": "ki"},
		"spec":       spec,
	})
	require.NoError(t, err)
	return pb
}

func mustChildStruct(t *testing.T, obj map[string]any) *structpb.Struct {
	t.Helper()
	pb, err := structpb.NewStruct(obj)
	require.NoError(t, err)
	return pb
}

// TestKargoConfigMapUpToDate_SubsetBehavior checks the additive
// kargoConfigMap drift contract: desired keys must match observed
// values, while extra server-side keys are ignored.
func TestKargoConfigMapUpToDate_SubsetBehavior(t *testing.T) {
	desired := map[string]string{"foo": "bar", "baz": "qux"}
	desiredHash := hashKargoConfigMap(desired)

	// Exact match.
	exp := &kargov1.ExportKargoInstanceResponse{
		KargoConfigmap: mustCMStruct(t, map[string]string{"foo": "bar", "baz": "qux"}),
	}
	ok, _, err := kargoConfigMapUpToDate(desired, exp, "")
	require.NoError(t, err)
	assert.True(t, ok)

	// Observed has an extra key; still up to date under subset semantics.
	exp = &kargov1.ExportKargoInstanceResponse{
		KargoConfigmap: mustCMStruct(t, map[string]string{"foo": "bar", "baz": "qux", "extra": "x"}),
	}
	ok, _, err = kargoConfigMapUpToDate(desired, exp, "")
	require.NoError(t, err)
	assert.True(t, ok, "extra server-side keys must not fire drift")

	// Missing key.
	exp = &kargov1.ExportKargoInstanceResponse{
		KargoConfigmap: mustCMStruct(t, map[string]string{"foo": "bar"}),
	}
	ok, observed, err := kargoConfigMapUpToDate(desired, exp, "")
	require.NoError(t, err)
	assert.False(t, ok, "missing desired key must fire drift")
	assert.Equal(t, "bar", observed["foo"])

	// Divergent value.
	exp = &kargov1.ExportKargoInstanceResponse{
		KargoConfigmap: mustCMStruct(t, map[string]string{"foo": "wrong", "baz": "qux"}),
	}
	ok, _, err = kargoConfigMapUpToDate(desired, exp, "")
	require.NoError(t, err)
	assert.False(t, ok, "divergent value must fire drift")

	// No ConfigMap struct on the Export response, hash matches the
	// last-applied state: defer drift. Some gateway builds omit
	// kargo_configmap entirely on freshly-Applied instances; the hash
	// fallback proves the desired CM has already been Applied so the
	// reconcile path stays quiet across polls.
	exp = &kargov1.ExportKargoInstanceResponse{}
	ok, _, err = kargoConfigMapUpToDate(desired, exp, desiredHash)
	require.NoError(t, err)
	assert.True(t, ok, "absent gateway ConfigMap with matching hash must defer drift")

	// Same Export shape, but the hash does not match the last-applied
	// state. The desired CM has changed since the last Apply, so drift
	// must fire and the next reconcile re-Applies.
	ok, _, err = kargoConfigMapUpToDate(desired, exp, "stale-hash")
	require.NoError(t, err)
	assert.False(t, ok, "absent gateway ConfigMap with stale hash must fire drift")

	// Hash empty (first Observe before any Apply has recorded it):
	// drift fires so the first Apply runs and seeds the hash.
	ok, _, err = kargoConfigMapUpToDate(desired, exp, "")
	require.NoError(t, err)
	assert.False(t, ok, "absent gateway ConfigMap with no recorded hash must fire drift on first Observe")

	// Empty desired means nothing to compare.
	ok, _, err = kargoConfigMapUpToDate(nil, exp, "")
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestKargoResourcesUpToDate_ProjectDescriptionExportGapUsesHash(t *testing.T) {
	desired := []runtime.RawExtension{
		mustRawMap(t, map[string]any{
			"apiVersion": "kargo.akuity.io/v1alpha1",
			"kind":       "Project",
			"metadata":   map[string]any{"name": "smoke-proj"},
			"spec":       map[string]any{"description": "smoke"},
		}),
		mustRawMap(t, map[string]any{
			"apiVersion": "kargo.akuity.io/v1alpha1",
			"kind":       "Warehouse",
			"metadata":   map[string]any{"name": "smoke-wh"},
			"spec": map[string]any{
				"subscriptions": []any{
					map[string]any{"image": map[string]any{"repoURL": "ghcr.io/acme/app"}},
				},
			},
		}),
	}
	lastAppliedHash, err := hashKargoResources(desired)
	require.NoError(t, err)

	exp := &kargov1.ExportKargoInstanceResponse{
		Projects: []*structpb.Struct{
			mustChildStruct(t, map[string]any{
				"apiVersion": "kargo.akuity.io/v1alpha1",
				"kind":       "Project",
				"metadata":   map[string]any{"name": "smoke-proj"},
			}),
		},
		Warehouses: []*structpb.Struct{
			mustChildStruct(t, map[string]any{
				"apiVersion": "kargo.akuity.io/v1alpha1",
				"kind":       "Warehouse",
				"metadata":   map[string]any{"name": "smoke-wh"},
				"spec": map[string]any{
					"subscriptions": []any{
						map[string]any{"image": map[string]any{"repoURL": "ghcr.io/acme/app"}},
					},
				},
			}),
		},
	}

	ok, report, err := kargoResourcesUpToDate(desired, exp, lastAppliedHash)
	require.NoError(t, err)
	assert.True(t, ok, "last-applied Project description export gap should not drift")
	assert.True(t, report.Empty())

	ok, report, err = kargoResourcesUpToDate(desired, exp, "")
	require.NoError(t, err)
	assert.False(t, ok, "without a matching last-applied hash the Project description must still fire Apply")
	assert.Len(t, report.Changed, 1)

	ok, report, err = kargoResourcesUpToDate(desired, exp, "deadbeef")
	require.NoError(t, err)
	assert.False(t, ok, "stale last-applied hash must not suppress a Project description diff")
	assert.Len(t, report.Changed, 1)
}

func TestKargoResourcesUpToDate_ProjectDescriptionHashDoesNotMaskOtherDrift(t *testing.T) {
	desired := []runtime.RawExtension{
		mustRawMap(t, map[string]any{
			"apiVersion": "kargo.akuity.io/v1alpha1",
			"kind":       "Project",
			"metadata":   map[string]any{"name": "smoke-proj"},
			"spec": map[string]any{
				"description": "smoke",
				"promotionPolicies": []any{
					map[string]any{"stage": "prod"},
				},
			},
		}),
	}
	lastAppliedHash, err := hashKargoResources(desired)
	require.NoError(t, err)
	exp := &kargov1.ExportKargoInstanceResponse{
		Projects: []*structpb.Struct{
			mustChildStruct(t, map[string]any{
				"apiVersion": "kargo.akuity.io/v1alpha1",
				"kind":       "Project",
				"metadata":   map[string]any{"name": "smoke-proj"},
			}),
		},
	}

	ok, report, err := kargoResourcesUpToDate(desired, exp, lastAppliedHash)
	require.NoError(t, err)
	assert.False(t, ok, "hash suppression is limited to Project.spec.description")
	assert.Len(t, report.Changed, 1)
}

func TestKargoResourcesUpToDate_UnindexableExportErrors(t *testing.T) {
	project := map[string]any{
		"apiVersion": "kargo.akuity.io/v1alpha1",
		"kind":       "Project",
		"metadata":   map[string]any{"name": "smoke-proj"},
	}
	desired := []runtime.RawExtension{mustRawMap(t, project)}

	for name, tc := range map[string]struct {
		exp     *kargov1.ExportKargoInstanceResponse
		wantErr string
	}{
		"child without metadata.name": {
			exp: &kargov1.ExportKargoInstanceResponse{
				Stages: []*structpb.Struct{
					mustChildStruct(t, map[string]any{
						"apiVersion": "kargo.akuity.io/v1alpha1",
						"kind":       "Stage",
						"metadata":   map[string]any{"namespace": "smoke-proj"},
					}),
				},
			},
			wantErr: "missing metadata.name",
		},
		"duplicate child": {
			exp: &kargov1.ExportKargoInstanceResponse{
				Projects: []*structpb.Struct{mustChildStruct(t, project), mustChildStruct(t, project)},
			},
			wantErr: "duplicate child identity",
		},
	} {
		t.Run(name, func(t *testing.T) {
			ok, _, err := kargoResourcesUpToDate(desired, tc.exp, "")
			require.ErrorContains(t, err, tc.wantErr)
			assert.False(t, ok)
		})
	}
}

func TestObserve_UnindexableExportedResources(t *testing.T) {
	for name, tc := range map[string]struct {
		deleting bool
		wantErr  string
	}{
		"observe fails":         {wantErr: `exported resources: struct 0 (kind "Project"): missing metadata.name`},
		"delete is not blocked": {deleting: true},
	} {
		t.Run(name, func(t *testing.T) {
			e, mc := newExt(t)
			ki := newKI()
			ki.Spec.ForProvider.Resources = []runtime.RawExtension{
				mustRawMap(t, map[string]any{
					"apiVersion": "kargo.akuity.io/v1alpha1",
					"kind":       "Project",
					"metadata":   map[string]any{"name": "smoke-proj"},
				}),
			}
			meta.SetExternalName(ki, "ki")
			if tc.deleting {
				now := metav1.Now()
				ki.SetDeletionTimestamp(&now)
			}

			mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
				Id:           "id-1",
				Name:         "ki",
				Version:      "v1.0.0",
				HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
			}, nil)
			mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
				Return(unindexableProjectExport(t), nil).Times(1)

			obs, err := e.Observe(context.Background(), ki)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				synced := ki.GetCondition(xpv2.TypeSynced)
				assert.Equal(t, corev1.ConditionFalse, synced.Status)
				assert.Equal(t, xpv2.ReasonReconcileError, synced.Reason)
				return
			}
			require.NoError(t, err)
			assert.True(t, obs.ResourceExists)
		})
	}
}

func TestObserve_SecretRotationNotBlockedByUnindexableExport(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "k8s-secret"},
		Data:       map[string][]byte{"password": []byte("rotated")},
	}).Build()
	e, mc := newExt(t)
	e.Kube = kube

	ki := newKI()
	ki.Spec.ForProvider.KargoRepoCredentialSecretRefs = repoCredSecretRefs()
	ki.Spec.ForProvider.Resources = []runtime.RawExtension{
		mustRawMap(t, map[string]any{
			"apiVersion": "kargo.akuity.io/v1alpha1",
			"kind":       "Project",
			"metadata":   map[string]any{"name": "smoke-proj"},
		}),
	}
	ki.Status.AtProvider.SecretHash = "hash-before-rotation"
	meta.SetExternalName(ki, "ki")

	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
		Id:           "id-1",
		Name:         "ki",
		Version:      "v1.0.0",
		HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
		Return(unindexableProjectExport(t), nil).Times(1)

	obs, err := e.Observe(context.Background(), ki)
	require.NoError(t, err)
	assert.False(t, obs.ResourceUpToDate, "a rotated Secret must trigger Update")
}

func TestObserve_DeleteNotBlockedByUnresolvableSecret(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	e, mc := newExt(t)
	e.Kube = fake.NewClientBuilder().WithScheme(scheme).Build()

	ki := newKI()
	ki.Spec.ForProvider.KargoRepoCredentialSecretRefs = repoCredSecretRefs()
	meta.SetExternalName(ki, "ki")
	now := metav1.Now()
	ki.SetDeletionTimestamp(&now)

	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
		Id:           "id-1",
		Name:         "ki",
		Version:      "v1.0.0",
		HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
		Return(&kargov1.ExportKargoInstanceResponse{}, nil).Times(1)

	obs, err := e.Observe(context.Background(), ki)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
}

func TestObserve_DeleteNotBlockedByKargoConfigMapError(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	ki.Spec.ForProvider.KargoConfigMap = map[string]string{
		"adminAccountEnabled":   "true",
		"admin_account_enabled": "false",
	}
	meta.SetExternalName(ki, "ki")
	now := metav1.Now()
	ki.SetDeletionTimestamp(&now)

	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
		Id:           "id-1",
		Name:         "ki",
		Version:      "v1.0.0",
		HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
		Return(&kargov1.ExportKargoInstanceResponse{}, nil).Times(1)

	obs, err := e.Observe(context.Background(), ki)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
}

func TestObserve_ExportFailureWithExportBasedChecks(t *testing.T) {
	project := []runtime.RawExtension{mustRawMap(t, map[string]any{
		"apiVersion": "kargo.akuity.io/v1alpha1",
		"kind":       "Project",
		"metadata":   map[string]any{"name": "smoke-proj"},
	})}
	for name, tc := range map[string]struct {
		setup        func(t *testing.T, e *external, ki *v1alpha1.KargoInstance)
		wantErr      bool
		wantUpToDate bool
	}{
		"resources set": {
			setup: func(_ *testing.T, _ *external, ki *v1alpha1.KargoInstance) {
				ki.Spec.ForProvider.Resources = project
			},
			wantErr: true,
		},
		"kargoConfigMap set": {
			setup: func(_ *testing.T, _ *external, ki *v1alpha1.KargoInstance) {
				ki.Spec.ForProvider.KargoConfigMap = map[string]string{"adminAccountEnabled": "true"}
			},
			wantErr: true,
		},
		"resources set while deleting": {
			setup: func(_ *testing.T, _ *external, ki *v1alpha1.KargoInstance) {
				ki.Spec.ForProvider.Resources = project
				now := metav1.Now()
				ki.SetDeletionTimestamp(&now)
			},
			wantUpToDate: true,
		},
		"resources set and a Secret rotated": {
			setup: func(t *testing.T, e *external, ki *v1alpha1.KargoInstance) {
				scheme := runtime.NewScheme()
				require.NoError(t, corev1.AddToScheme(scheme))
				e.Kube = fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "k8s-secret"},
					Data:       map[string][]byte{"password": []byte("rotated")},
				}).Build()
				ki.Spec.ForProvider.Resources = project
				ki.Spec.ForProvider.KargoRepoCredentialSecretRefs = repoCredSecretRefs()
				ki.Status.AtProvider.SecretHash = "hash-before-rotation"
			},
			wantUpToDate: false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, mc := newExt(t)
			ki := newKI()
			tc.setup(t, e, ki)
			meta.SetExternalName(ki, "ki")

			mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
				Id:           "id-1",
				Name:         "ki",
				Version:      "v1.0.0",
				HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
			}, nil)
			mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
				Return(nil, errors.Wrap(grpcstatus.Error(codes.Unavailable, "unavailable"), "could not export kargo instance id-1")).
				Times(1)

			obs, err := e.Observe(context.Background(), ki)
			if tc.wantErr {
				require.ErrorContains(t, err, "could not export kargo instance id-1")
				synced := ki.GetCondition(xpv2.TypeSynced)
				assert.Equal(t, corev1.ConditionFalse, synced.Status)
				assert.Equal(t, xpv2.ReasonReconcileError, synced.Reason)
				return
			}
			require.NoError(t, err)
			assert.True(t, obs.ResourceExists)
			assert.Equal(t, tc.wantUpToDate, obs.ResourceUpToDate)
		})
	}
}

// unindexableProjectExport returns an export whose only Project has no name.
func unindexableProjectExport(t *testing.T) *kargov1.ExportKargoInstanceResponse {
	t.Helper()
	return &kargov1.ExportKargoInstanceResponse{
		Projects: []*structpb.Struct{
			mustChildStruct(t, map[string]any{
				"apiVersion": "kargo.akuity.io/v1alpha1",
				"kind":       "Project",
				"metadata":   map[string]any{},
			}),
		},
	}
}

func repoCredSecretRefs() []v1alpha1.KargoRepoCredentialSecretRef {
	return []v1alpha1.KargoRepoCredentialSecretRef{{
		NamedSecretReference: v1alpha1.NamedSecretReference{
			Name:      "repo-github",
			SecretRef: xpv2.SecretReference{Namespace: "ns", Name: "k8s-secret"},
		},
		ProjectNamespace: "platform",
		CredType:         "git",
	}}
}

func TestObserve_EmptyKargoConfigMapIsNoOpinion(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	ki.Spec.ForProvider.KargoConfigMap = nil
	meta.SetExternalName(ki, "ki")

	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
		Id:           "id-1",
		Name:         "ki",
		Version:      "v1.0.0",
		HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
		Return(&kargov1.ExportKargoInstanceResponse{}, nil).Times(1)

	obs, err := e.Observe(context.Background(), ki)
	require.NoError(t, err)
	assert.True(t, obs.ResourceUpToDate, "removing kargoConfigMap keys from spec stops managing them and must not force Apply")
}

// TestObserve_RepoCredsHashOnlyNoPeriodicReapply locks in the
// provider-side ownership contract: repo credentials are re-applied
// when the local desired Secret hash changes, not periodically to
// overwrite platform-side manual edits or deletions.
func TestObserve_RepoCredsHashOnlyNoPeriodicReapply(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	backing := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "k8s-secret"},
		Data:       map[string][]byte{"password": []byte("p")},
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(backing).Build()

	mc := mockclient.NewMockClient(gomock.NewController(t))
	e := &external{ExternalClient: base.ExternalClient{Client: mc, Kube: kube, Logger: logging.NewNopLogger()}}

	ki := newKI()
	ki.Spec.ForProvider.KargoRepoCredentialSecretRefs = []v1alpha1.KargoRepoCredentialSecretRef{{
		NamedSecretReference: v1alpha1.NamedSecretReference{
			Name:      "repo-github",
			SecretRef: xpv2.SecretReference{Namespace: "ns", Name: "k8s-secret"},
		},
		ProjectNamespace: "platform",
		CredType:         "git",
	}}
	meta.SetExternalName(ki, "ki")

	// Bootstrap: simulate the hash already being up to date. With
	// periodic reapply removed, repo credentials alone must not force
	// another Apply.
	sec, err := resolveKargoSecrets(context.Background(), kube, ki)
	require.NoError(t, err)
	ki.Status.AtProvider.SecretHash = sec.Hash()

	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
		Id: "id-1", Name: "ki", Version: "v1.0.0",
		HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
		Return(&kargov1.ExportKargoInstanceResponse{}, nil).Times(1)

	obs, err := e.Observe(context.Background(), ki)
	require.NoError(t, err)
	assert.True(t, obs.ResourceUpToDate, "matching local hash must not force periodic re-Apply")
}

func TestExtractKargoConfigMapData_ShapeGuards(t *testing.T) {
	got, present, err := extractKargoConfigMapData(nil)
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.False(t, present, "nil pb must report not-present so callers can defer drift")

	pb, err := structpb.NewStruct(map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
	})
	require.NoError(t, err)
	got, present, err = extractKargoConfigMapData(pb)
	require.NoError(t, err)
	assert.Nil(t, got, "struct without data key is treated as not-present")
	assert.False(t, present, "missing data sub-tree must report not-present")

	pb, err = structpb.NewStruct(map[string]any{
		"data": "not-a-map",
	})
	require.NoError(t, err)
	_, _, err = extractKargoConfigMapData(pb)
	require.Error(t, err, "non-object data must surface an error so drift doesn't silently pass")
}

func TestKargoConfigMapUpToDate_CanonicalizesBoolValues(t *testing.T) {
	desired := map[string]string{"adminAccountEnabled": "true"}
	pb, err := structpb.NewStruct(map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": "kargo-cm"},
		"data": map[string]any{
			"adminAccountEnabled": true,
		},
	})
	require.NoError(t, err)

	ok, observed, err := kargoConfigMapUpToDate(desired, &kargov1.ExportKargoInstanceResponse{KargoConfigmap: pb}, "")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "true", observed["adminAccountEnabled"])
}

func TestKargoConfigMapUpToDate_CanonicalizesKnownAliases(t *testing.T) {
	desired := map[string]string{"admin_account_token_ttl": "24h"}
	pb, err := structpb.NewStruct(map[string]any{
		"data": map[string]any{
			"adminAccountTokenTtl": "24h",
		},
	})
	require.NoError(t, err)

	ok, observed, err := kargoConfigMapUpToDate(desired, &kargov1.ExportKargoInstanceResponse{KargoConfigmap: pb}, "")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "24h", observed["adminAccountTokenTtl"])
}

// TestUpdate_DelegatesToApply covers the Update path: Update must reuse
// apply() so the same orchestration (secrets, configmap, spec,
// repo-creds) runs once the external name is set.
func TestUpdate_DelegatesToApply(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	_, err := e.Update(context.Background(), ki)
	require.NoError(t, err)
}

// TestUpdate_ApplyErr surfaces gateway errors on Update.
func TestUpdate_ApplyErr(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(errors.New("boom")).Times(1)
	_, err := e.Update(context.Background(), ki)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
}

// TestCreate_ApplyErr covers the Create error path so ApplyKargoInstance
// failures are not silently accepted.
func TestCreate_ApplyErr(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(errors.New("boom")).Times(1)
	_, err := e.Create(context.Background(), ki)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
	assert.Empty(t, meta.GetExternalName(ki), "external name must not be set on Apply failure")
}

// TestUpdate_InvalidArgument_Terminal asserts that the gateway returning
// codes.InvalidArgument from Apply (e.g. a SecretRef populated with a
// reserved key like server.secretkey or a Kargo repo cred whose project
// namespace doesn't yet exist on the cluster) is wrapped as
// reason.Terminal so retries don't hammer portal-server until the user
// fixes the spec.
func TestUpdate_InvalidArgument_Terminal(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(grpcstatus.Error(codes.InvalidArgument, "reserved key admin.password")).
		Times(1)
	_, err := e.Update(context.Background(), ki)
	require.Error(t, err)
	assert.True(t, reason.IsTerminal(err),
		"InvalidArgument from ApplyKargoInstance must be reason.Terminal-classified, got %T %v", err, err)
}

// TestCreate_InvalidArgument_Terminal mirrors the Update assertion for
// the Create path. A first-Apply rejection must not hot-loop either.
func TestCreate_InvalidArgument_Terminal(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(grpcstatus.Error(codes.InvalidArgument, "kargo project namespace not found")).
		Times(1)
	_, err := e.Create(context.Background(), ki)
	require.Error(t, err)
	assert.True(t, reason.IsTerminal(err),
		"InvalidArgument from ApplyKargoInstance must be reason.Terminal-classified, got %T %v", err, err)
	assert.Empty(t, meta.GetExternalName(ki))
}

// TestUpdate_ProvisioningWait_NotTerminal locks in that the
// "still being provisioned" InvalidArgument substring stays retryable
// rather than being downgraded to Terminal. KargoInstance bootstrapping
// is transient.
func TestUpdate_ProvisioningWait_NotTerminal(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(provisioningWaitErr()).Times(1)
	_, err := e.Update(context.Background(), ki)
	require.Error(t, err)
	assert.False(t, reason.IsTerminal(err),
		"provisioning-wait InvalidArgument must stay retryable, got Terminal: %v", err)
	assert.True(t, reason.IsRetryable(err))
}

// TestCreate_ResolvesDefaultWorkspace covers the symptom where a user
// creates a KargoInstance without spec.forProvider.workspace. The
// gateway's ApplyKargoInstance route is workspace-scoped
// (/orgs/{org}/workspaces/{workspace_id}/kargo/instances/{id}/apply);
// without resolution the empty path segment 404s and the reconciler
// hot-loops. The fix calls ResolveWorkspace("") to discover the
// organization's default workspace, stamps the canonical ID on
// status.atProvider.workspace, and routes ApplyKargoInstance through
// the resolved ID.
func TestCreate_ResolvesDefaultWorkspace(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	// Clear the test fixture's pre-stashed workspace so apply() takes
	// the resolution path.
	ki.Status.AtProvider.Workspace = ""
	ki.Spec.ForProvider.Workspace = ""

	mc.EXPECT().ResolveWorkspace(gomock.Any(), "").
		Return(&orgcv1.Workspace{Id: "ws-default-id", Name: "default", IsDefault: true}, nil).Times(1)

	var captured *kargov1.ApplyKargoInstanceRequest
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, req *kargov1.ApplyKargoInstanceRequest) error {
			captured = req
			return nil
		}).Times(1)

	_, err := e.Create(context.Background(), ki)
	require.NoError(t, err)
	require.NotNil(t, captured)
	assert.Equal(t, "ws-default-id", captured.GetWorkspaceId(),
		"ApplyKargoInstance must route through the resolved default workspace ID, not empty")
	assert.Equal(t, "ws-default-id", ki.Status.AtProvider.Workspace,
		"resolved workspace ID must be cached on status.atProvider.workspace for future reconciles")
}

// TestCreate_ResolvesNamedWorkspace exercises the spec-pinned path:
// when the user names a workspace, ResolveWorkspace is called with
// that name and the canonical ID flows into ApplyKargoInstance.
func TestCreate_ResolvesNamedWorkspace(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	ki.Status.AtProvider.Workspace = ""
	ki.Spec.ForProvider.Workspace = "platform"

	mc.EXPECT().ResolveWorkspace(gomock.Any(), "platform").
		Return(&orgcv1.Workspace{Id: "ws-platform-id", Name: "platform"}, nil).Times(1)

	var captured *kargov1.ApplyKargoInstanceRequest
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, req *kargov1.ApplyKargoInstanceRequest) error {
			captured = req
			return nil
		}).Times(1)

	_, err := e.Create(context.Background(), ki)
	require.NoError(t, err)
	require.NotNil(t, captured)
	assert.Equal(t, "ws-platform-id", captured.GetWorkspaceId())
	assert.Equal(t, "ws-platform-id", ki.Status.AtProvider.Workspace)
}

// TestUpdate_ReusesCachedWorkspace verifies the short-circuit: once
// status.atProvider.workspace carries a canonical ID, the apply path
// must not re-resolve via the org gateway. Re-resolving on every
// reconcile would defeat the cache and re-introduce the ListWorkspaces
// round-trip cost on the hot path.
func TestUpdate_ReusesCachedWorkspace(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	ki.Status.AtProvider.Workspace = "ws-existing-id"
	ki.Spec.ForProvider.Workspace = ""

	// No ResolveWorkspace expectation; gomock will fail the test if
	// the controller calls it.
	var captured *kargov1.ApplyKargoInstanceRequest
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, req *kargov1.ApplyKargoInstanceRequest) error {
			captured = req
			return nil
		}).Times(1)

	_, err := e.Update(context.Background(), ki)
	require.NoError(t, err)
	require.NotNil(t, captured)
	assert.Equal(t, "ws-existing-id", captured.GetWorkspaceId())
}

func TestUpdate_ReusesCanonicalSpecWorkspace(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	ki.Status.AtProvider.Workspace = "ws-existing-id"
	ki.Spec.ForProvider.Workspace = "ws-existing-id"

	// No ResolveWorkspace expectation: when spec already carries the
	// canonical workspace ID stamped in status, re-listing workspaces is
	// unnecessary.
	var captured *kargov1.ApplyKargoInstanceRequest
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, req *kargov1.ApplyKargoInstanceRequest) error {
			captured = req
			return nil
		}).Times(1)

	_, err := e.Update(context.Background(), ki)
	require.NoError(t, err)
	require.NotNil(t, captured)
	assert.Equal(t, "ws-existing-id", captured.GetWorkspaceId())
}

// TestCreate_WorkspaceResolutionErr surfaces ListWorkspaces failures
// without firing ApplyKargoInstance. Sending Apply with an empty
// workspace_id is the bug we're trying to prevent.
func TestCreate_WorkspaceResolutionErr(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	ki.Status.AtProvider.Workspace = ""
	ki.Spec.ForProvider.Workspace = ""

	mc.EXPECT().ResolveWorkspace(gomock.Any(), "").
		Return(nil, errors.New("list workspaces failed")).Times(1)
	// No ApplyKargoInstance expectation; must not fire on resolution
	// failure.

	_, err := e.Create(context.Background(), ki)
	require.Error(t, err)
	assert.Empty(t, ki.Status.AtProvider.Workspace,
		"workspace must remain unset when resolution fails")
}

func TestCreate_MissingPinnedWorkspaceIsTerminal(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	ki.Status.AtProvider.Workspace = ""
	ki.Spec.ForProvider.Workspace = "missing-workspace"

	mc.EXPECT().ResolveWorkspace(gomock.Any(), "missing-workspace").
		Return(nil, reason.AsNotFound(errors.New("workspace not found"))).Times(1)
	// No ApplyKargoInstance expectation; a user-supplied bad workspace
	// should stop as terminal configuration, not hot-loop Apply.

	_, err := e.Create(context.Background(), ki)
	require.Error(t, err)
	assert.True(t, reason.IsTerminal(err))
	assert.Empty(t, ki.Status.AtProvider.Workspace)
}

// TestDelete_EmptyExternalName short-circuits before the gateway call
// so Crossplane can release the finalizer on MRs that never got an
// external name (Create failed before SetExternalName).
func TestDelete_EmptyExternalName(t *testing.T) {
	e, _ := newExt(t)
	ki := newKI()
	// external-name deliberately unset.
	_, err := e.Delete(context.Background(), ki)
	require.NoError(t, err)
}

// TestDelete_GenericErrPropagates surfaces gateway errors on Delete.
func TestDelete_GenericErrPropagates(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().DeleteKargoInstance(gomock.Any(), "ki").
		Return(errors.New("boom")).Times(1)
	_, err := e.Delete(context.Background(), ki)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
}

// TestObserve_ProvisioningWait covers the short-circuit contract: the
// gateway reports the KargoInstance is still bootstrapping, so the
// controller parks it Unavailable + UpToDate to stop re-applying while
// Crossplane waits.
func TestObserve_ProvisioningWait(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").
		Return(nil, provisioningWaitErr()).Times(1)

	obs, err := e.Observe(context.Background(), ki)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	assert.True(t, obs.ResourceUpToDate)
	got := ki.Status.GetCondition(xpv2.TypeReady)
	assert.Equal(t, xpv2.Unavailable().Type, got.Type)
	assert.Equal(t, xpv2.Unavailable().Status, got.Status)
	assert.Equal(t, xpv2.Unavailable().Reason, got.Reason)
}

// TestObserve_GenericErrPropagates covers Get's non-transient error
// branch; surface rather than swallow.
func TestObserve_GenericErrPropagates(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")
	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").
		Return(nil, errors.New("boom")).Times(1)
	_, err := e.Observe(context.Background(), ki)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
}

// TestObserve_PinnedAgentVersion_DriftAgainstExport mirrors the Instance
// cases on the Kargo side, where the observed spec is rebuilt from the
// Export payload at spec.kargoInstanceSpec.pinnedAgentVersion.
func TestObserve_PinnedAgentVersion_DriftAgainstExport(t *testing.T) {
	cases := []struct {
		name     string
		desired  *string
		exported map[string]any
		upToDate bool
	}{
		{"pinned matches export", new("0.5.88"), map[string]any{"pinnedAgentVersion": "0.5.88"}, true},
		{"pinned but export unpinned", new("0.5.88"), map[string]any{}, false},
		{"explicit empty against pinned export", new(""), map[string]any{"pinnedAgentVersion": "0.5.98"}, false},
		{"explicit empty against unpinned export", new(""), map[string]any{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, mc := newExt(t)
			ki := newKI()
			ki.Spec.ForProvider.Kargo.KargoInstanceSpec.PinnedAgentVersion = tc.desired
			meta.SetExternalName(ki, "ki")
			mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
				Id:           "id-1",
				Name:         "ki",
				Version:      "v1.0.0",
				HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
			}, nil).Times(1)
			mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
				Return(&kargov1.ExportKargoInstanceResponse{
					Kargo: mustKargoStruct(t, map[string]any{
						"version":           "v1.0.0",
						"kargoInstanceSpec": tc.exported,
					}),
				}, nil).Times(1)

			obs, err := e.Observe(context.Background(), ki)
			require.NoError(t, err)
			assert.Equal(t, tc.upToDate, obs.ResourceUpToDate)
			if tc.upToDate && tc.desired != nil && *tc.desired != "" {
				assert.Equal(t, tc.desired, ki.Status.AtProvider.Kargo.KargoInstanceSpec.PinnedAgentVersion)
			}
		})
	}
}

// TestDriftSpec_NilPresence_OmittedPinAdoptsObservedPin mirrors the
// Instance case: without presence projection an omitted pin must still
// read as no opinion, while "" and a value keep their meaning.
func TestDriftSpec_NilPresence_OmittedPinAdoptsObservedPin(t *testing.T) {
	cases := []struct {
		name     string
		desired  *string
		upToDate bool
	}{
		{"omitted adopts server pin", nil, true},
		{"explicit empty still clears", new(""), false},
		{"other value still enforces", new("0.5.88"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			desired := newKI().Spec.ForProvider
			observed := newKI().Spec.ForProvider
			desired.Kargo.KargoInstanceSpec.PinnedAgentVersion = tc.desired
			observed.Kargo.KargoInstanceSpec.PinnedAgentVersion = new("0.5.98")

			ok, err := driftSpec().UpToDate(context.Background(), &desired, &observed)
			require.NoError(t, err)
			assert.Equal(t, tc.upToDate, ok)
		})
	}
}

// GetKargoInstance encodes a false mcpServer.enabled by omitting it, and the
// CRD requires the field, so status must still carry enabled: false when
// Observe falls back to Get.
func TestObserve_GetFallbackKeepsMCPServerEnabledInStatus(t *testing.T) {
	e, mc := newExt(t)
	ki := newKI()
	meta.SetExternalName(ki, "ki")

	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
		Id:           "id-1",
		Name:         "ki",
		Version:      "v1.0.0",
		HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
		Spec:         &kargov1.KargoInstanceSpec{McpServer: &mcpv1.MCPServerConfig{}},
	}, nil)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").
		Return(nil, errors.New("export down")).Times(1)

	obs, err := e.Observe(context.Background(), ki)
	require.NoError(t, err)
	assert.True(t, obs.ResourceUpToDate)
	got, err := json.Marshal(ki.Status.AtProvider.Kargo.KargoInstanceSpec.McpServer)
	require.NoError(t, err)
	assert.JSONEq(t, `{"enabled":false}`, string(got))
}

// The platform stores an empty claim value list as null, Export returns it as
// null and GetKargoInstance leaves it out, but the CRD requires values.
func TestObserve_EmptyClaimValuesInStatus(t *testing.T) {
	for name, exportErr := range map[string]error{
		"export":       nil,
		"get fallback": errors.New("export down"),
	} {
		t.Run(name, func(t *testing.T) {
			e, mc := newExt(t)
			ki := newKI()
			meta.SetExternalName(ki, "ki")

			mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
				Id:           "id-1",
				Name:         "ki",
				Version:      "v1.0.0",
				HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
				OidcConfig: &kargov1.KargoOidcConfig{
					Enabled: true,
					AdminAccount: &kargov1.KargoPredefinedAccountData{
						Claims: map[string]*kargov1.KargoPredefinedAccountClaimValue{"groups": {}},
					},
				},
			}, nil)
			export := mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").Times(1)
			if exportErr != nil {
				export.Return(nil, exportErr)
			} else {
				export.Return(&kargov1.ExportKargoInstanceResponse{Kargo: mustKargoStruct(t, map[string]any{
					"version": "v1.0.0",
					"oidcConfig": map[string]any{
						"enabled": true,
						"adminAccount": map[string]any{
							"claims": map[string]any{"groups": map[string]any{"values": nil}},
						},
					},
				})}, nil)
			}

			_, err := e.Observe(context.Background(), ki)
			require.NoError(t, err)
			got, err := json.Marshal(ki.Status.AtProvider.Kargo.OidcConfig.AdminAccount)
			require.NoError(t, err)
			assert.JSONEq(t, `{"claims":{"groups":{"values":[]}}}`, string(got))
		})
	}
}
