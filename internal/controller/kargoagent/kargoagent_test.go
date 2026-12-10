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

package kargoagent

import (
	"context"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	argocdv1 "github.com/akuity/api-client-go/pkg/api/gen/argocd/v1"
	kargov1 "github.com/akuity/api-client-go/pkg/api/gen/kargo/v1"
	health "github.com/akuity/api-client-go/pkg/api/gen/types/status/health/v1"
	reconv1 "github.com/akuity/api-client-go/pkg/api/gen/types/status/reconciliation/v1"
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
	return status.Error(codes.InvalidArgument, "instance still being provisioned")
}

func newAgent() *v1alpha1.KargoAgent {
	return &v1alpha1.KargoAgent{
		ObjectMeta: metav1.ObjectMeta{Name: "agt", Namespace: "ns"},
		Spec: v1alpha1.KargoAgentSpec{
			ForProvider: v1alpha1.KargoAgentParameters{
				KargoInstanceID: "ki-1",
				Name:            "agt",
				KargoAgentSpec: crossplanetypes.KargoAgentSpec{
					Data: crossplanetypes.KargoAgentData{Size: crossplanetypes.KargoAgentSize("small")},
				},
			},
		},
	}
}

func newExt(t *testing.T) (*external, *mockclient.MockClient) {
	t.Helper()
	mc := mockclient.NewMockClient(gomock.NewController(t))
	return &external{ExternalClient: base.ExternalClient{Client: mc, Logger: logging.NewNopLogger()}}, mc
}

func mustKargoAgentStruct(t *testing.T, data map[string]any) *structpb.Struct {
	t.Helper()
	pb, err := structpb.NewStruct(map[string]any{
		"apiVersion": "kargo.akuity.io/v1alpha1",
		"kind":       "KargoAgent",
		"metadata":   map[string]any{"name": "agt"},
		"spec": map[string]any{
			"data": data,
		},
	})
	require.NoError(t, err)
	return pb
}

func TestObserve_NoExternalName(t *testing.T) {
	e, _ := newExt(t)
	obs, err := e.Observe(context.Background(), newAgent())
	require.NoError(t, err)
	assert.False(t, obs.ResourceExists)
}

func TestObserve_NotFound(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
		Return(nil, reason.AsNotFound(errors.New("no"))).Times(1)
	obs, err := e.Observe(context.Background(), a)
	require.NoError(t, err)
	assert.False(t, obs.ResourceExists)
}

func TestObserve_NotYetReconciled(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(&kargov1.KargoAgent{
		Id:                   "ag-1",
		Name:                 "agt",
		ReconciliationStatus: &reconv1.Status{Code: reconv1.StatusCode_STATUS_CODE_PROGRESSING},
	}, nil).Times(1)
	// Agent is still provisioning and not yet in Export's Agents slice.
	// Observe falls back to Get-derived drift, which surfaces the
	// (empty Data vs desired small) diff.
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "ki-1", "").
		Return(&kargov1.ExportKargoInstanceResponse{}, nil).Times(1)

	obs, err := e.Observe(context.Background(), a)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	assert.False(t, obs.ResourceUpToDate)
	assert.Nil(t, obs.ConnectionDetails)
}

func TestObserve_Reconciled(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(&kargov1.KargoAgent{
		Id:                   "ag-1",
		Name:                 "agt",
		Data:                 &kargov1.KargoAgentData{},
		ReconciliationStatus: &reconv1.Status{Code: reconv1.StatusCode_STATUS_CODE_SUCCESSFUL},
		HealthStatus:         &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil).Times(1)
	// Empty Agents list forces the Get-fallback path.
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "ki-1", "").
		Return(&kargov1.ExportKargoInstanceResponse{}, nil).Times(1)

	obs, err := e.Observe(context.Background(), a)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	assert.Nil(t, obs.ConnectionDetails)
}

func TestObserve_PodInheritMetadataPropagatesToAtProvider(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(&kargov1.KargoAgent{
		Id:   "ag-1",
		Name: "agt",
		Data: &kargov1.KargoAgentData{
			PodInheritMetadata: new(true),
		},
		ReconciliationStatus: &reconv1.Status{Code: reconv1.StatusCode_STATUS_CODE_SUCCESSFUL},
		HealthStatus:         &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil).Times(1)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "ki-1", "").
		Return(&kargov1.ExportKargoInstanceResponse{}, nil).Times(1)

	obs, err := e.Observe(context.Background(), a)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	require.NotNil(t, a.Status.AtProvider.KargoAgentSpec.Data.PodInheritMetadata)
	assert.True(t, *a.Status.AtProvider.KargoAgentSpec.Data.PodInheritMetadata)
}

func TestObserve_ExportedSpecPropagatesToAtProvider(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	a.Spec.ForProvider.KargoAgentSpec.Data.PodInheritMetadata = new(true)
	a.Spec.ForProvider.KargoAgentSpec.Data.AutoscalerConfig = &crossplanetypes.KargoAutoscalerConfig{
		KargoController: &crossplanetypes.KargoControllerAutoScalingConfig{
			ResourceMinimum: &crossplanetypes.KargoResources{Cpu: "100m", Mem: "256Mi"},
			ResourceMaximum: &crossplanetypes.KargoResources{Cpu: "1", Mem: "1Gi"},
		},
	}
	meta.SetExternalName(a, "agt")
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(&kargov1.KargoAgent{
		Id:   "ag-1",
		Name: "agt",
		Data: &kargov1.KargoAgentData{
			PodInheritMetadata: new(true),
		},
		ReconciliationStatus: &reconv1.Status{Code: reconv1.StatusCode_STATUS_CODE_SUCCESSFUL},
		HealthStatus:         &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil).Times(1)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "ki-1", "").
		Return(&kargov1.ExportKargoInstanceResponse{
			Agents: []*structpb.Struct{mustKargoAgentStruct(t, map[string]any{
				"size":               "small",
				"podInheritMetadata": true,
				"autoscalerConfig": map[string]any{
					"kargoController": map[string]any{
						"resourceMinimum": map[string]any{"cpu": "100m", "mem": "256Mi"},
						"resourceMaximum": map[string]any{"cpu": "1", "mem": "1Gi"},
					},
				},
			})},
		}, nil).Times(1)

	obs, err := e.Observe(context.Background(), a)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	assert.True(t, obs.ResourceUpToDate)
	require.NotNil(t, a.Status.AtProvider.KargoAgentSpec.Data.AutoscalerConfig)
	assert.Equal(t, a.Spec.ForProvider.KargoAgentSpec.Data.AutoscalerConfig,
		a.Status.AtProvider.KargoAgentSpec.Data.AutoscalerConfig)
}

func TestObserve_ExportFailureFallsBackToGet(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	a.Spec.ForProvider.KargoAgentSpec.Data = crossplanetypes.KargoAgentData{}
	meta.SetExternalName(a, "agt")
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(&kargov1.KargoAgent{
		Id:                   "ag-1",
		Name:                 "agt",
		Data:                 &kargov1.KargoAgentData{},
		ReconciliationStatus: &reconv1.Status{Code: reconv1.StatusCode_STATUS_CODE_SUCCESSFUL},
		HealthStatus:         &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil).Times(1)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "ki-1", "").
		Return(nil, errors.New("export down")).Times(1)

	obs, err := e.Observe(context.Background(), a)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	assert.True(t, obs.ResourceUpToDate)
}

func TestObserve_PodInheritMetadataDesiredTrueExportFalseDrifts(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	a.Spec.ForProvider.KargoAgentSpec.Data.PodInheritMetadata = new(true)
	meta.SetExternalName(a, "agt")
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(&kargov1.KargoAgent{
		Id:   "ag-1",
		Name: "agt",
		Data: &kargov1.KargoAgentData{
			PodInheritMetadata: new(false),
		},
		ReconciliationStatus: &reconv1.Status{Code: reconv1.StatusCode_STATUS_CODE_SUCCESSFUL},
		HealthStatus:         &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil).Times(1)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "ki-1", "").
		Return(&kargov1.ExportKargoInstanceResponse{
			Agents: []*structpb.Struct{mustKargoAgentStruct(t, map[string]any{
				"size":               "small",
				"podInheritMetadata": false,
			})},
		}, nil).Times(1)

	obs, err := e.Observe(context.Background(), a)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	assert.False(t, obs.ResourceUpToDate)
	require.NotNil(t, a.Status.AtProvider.KargoAgentSpec.Data.PodInheritMetadata)
	assert.False(t, *a.Status.AtProvider.KargoAgentSpec.Data.PodInheritMetadata)
}

// expectAgentAbsent mocks the existence check Create runs before the
// apply for an agent that does not exist yet.
func expectAgentAbsent(mc *mockclient.MockClient) {
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
		Return(nil, reason.AsNotFound(errors.New("no"))).Times(1)
}

func TestCreate_Apply(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()

	expectAgentAbsent(mc)
	var capturedReq *kargov1.ApplyKargoInstanceRequest
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, req *kargov1.ApplyKargoInstanceRequest) error {
		capturedReq = req
		return nil
	}).Times(1)

	_, err := e.Create(context.Background(), a)
	require.NoError(t, err)
	assert.Equal(t, "agt", meta.GetExternalName(a), "externalName is the user-supplied agent name; Apply has no response body")
	require.NotNil(t, capturedReq)
	assert.Equal(t, "ki-1", capturedReq.GetId())
	require.Len(t, capturedReq.GetAgents(), 1, "narrow-merge: only Agents populated, sibling fields left for KargoInstance MR")
}

// TestCreate_ApplyErrorRollsBackAgent covers ApplyKargoInstance stamping
// the agent row and still returning an error: Create must delete the row
// so the retried Create installs the manifests, and must not try to strip
// manifests that were never installed.
func TestCreate_ApplyErrorRollsBackAgent(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	a.Spec.ForProvider.EnableInClusterKubeConfig = true
	a.Spec.ForProvider.RemoveAgentResourcesOnDestroy = true

	expectAgentAbsent(mc)
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(status.Error(codes.Internal, "An internal error has occurred")).Times(1)
	mc.EXPECT().DeleteKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(nil).Times(1)

	_, err := e.Create(context.Background(), a)
	require.Error(t, err)
	assert.Empty(t, meta.GetExternalName(a))
}

// TestCreate_ApplyErrorKeepsExistingAgent covers Create running against
// an agent that existed before the apply: the failed apply must not
// delete it.
func TestCreate_ApplyErrorKeepsExistingAgent(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()

	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
		Return(&kargov1.KargoAgent{Id: "ag-1", Name: "agt"}, nil).Times(1)
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(status.Error(codes.InvalidArgument, "invalid agent")).Times(1)

	_, err := e.Create(context.Background(), a)
	require.Error(t, err)
	assert.Empty(t, meta.GetExternalName(a))
}

// TestCreate_ManifestFetchErrorKeepsExistingAgent covers a failure after
// the apply on an agent that existed before it: neither its row nor its
// installed manifests may be removed.
func TestCreate_ManifestFetchErrorKeepsExistingAgent(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	a.Spec.ForProvider.EnableInClusterKubeConfig = true
	a.Spec.ForProvider.RemoveAgentResourcesOnDestroy = true

	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
		Return(&kargov1.KargoAgent{Id: "ag-1", Name: "agt"}, nil).Times(1)
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	mc.EXPECT().GetKargoInstanceAgentManifests(gomock.Any(), "ki-1", "agt").
		Return("", status.Error(codes.FailedPrecondition, "kargo agent has not yet been reconciled")).Times(1)

	_, err := e.Create(context.Background(), a)
	require.Error(t, err)
	assert.Empty(t, meta.GetExternalName(a))
}

// TestCreate_ExistenceCheckErrorSkipsApply covers a failed existence
// check: without it Create cannot tell whether a failure may be rolled
// back, so it must not apply.
func TestCreate_ExistenceCheckErrorSkipsApply(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()

	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
		Return(nil, errors.New("boom")).Times(1)

	_, err := e.Create(context.Background(), a)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
}

// TestCreate_ResolveErrorSkipsRollback covers a failure before
// ApplyKargoInstance is called: there is no platform row to roll back.
func TestCreate_ResolveErrorSkipsRollback(t *testing.T) {
	e, _ := newExtWithInstance(t, nil)
	a := newAgent()
	a.Spec.ForProvider.KargoInstanceID = ""
	a.Spec.ForProvider.KargoInstanceRef = &v1alpha1.LocalReference{Name: "missing"}

	_, err := e.Create(context.Background(), a)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not resolve KargoInstanceRef")
}

func TestCreate_ManifestFetchFailedPreconditionRetryable(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	a.Spec.ForProvider.EnableInClusterKubeConfig = true

	expectAgentAbsent(mc)
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	mc.EXPECT().GetKargoInstanceAgentManifests(gomock.Any(), "ki-1", "agt").
		Return("", status.Error(codes.FailedPrecondition, "kargo agent has not yet been reconciled")).Times(1)
	mc.EXPECT().DeleteKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(nil).Times(1)

	_, err := e.Create(context.Background(), a)
	require.Error(t, err)
	assert.True(t, reason.IsRetryable(err))
	assert.False(t, reason.IsTerminal(err))
}

func TestDelete_CallsDelete(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	mc.EXPECT().DeleteKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(nil).Times(1)
	_, err := e.Delete(context.Background(), a)
	require.NoError(t, err)
}

func TestDelete_ConnectedAgentError_WrapsRetryable(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	mc.EXPECT().DeleteKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
		Return(errors.New("cannot delete: there are connected agent clusters")).Times(1)
	_, err := e.Delete(context.Background(), a)
	require.Error(t, err)
	assert.True(t, reason.IsRetryable(err))
}

// TestDelete_EmptyExternalName short-circuits before the gateway call
// so Crossplane can release the finalizer on MRs that never got an
// external name (e.g. Create failed before SetExternalName).
func TestDelete_EmptyExternalName(t *testing.T) {
	e, _ := newExt(t)
	a := newAgent()
	// external-name deliberately unset.
	_, err := e.Delete(context.Background(), a)
	require.NoError(t, err)
}

// TestDelete_GenericErrPropagates: a non-retryable gateway error on
// Delete must surface so managed.Reconciler backoff-requeues.
func TestDelete_GenericErrPropagates(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	mc.EXPECT().DeleteKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
		Return(errors.New("boom")).Times(1)
	_, err := e.Delete(context.Background(), a)
	require.Error(t, err)
	assert.False(t, reason.IsRetryable(err), "generic error must not be wrapped as retryable")
}

// expectAgentReads mocks the reads Update makes: one before Apply when the
// spec leaves the namespace empty, and one after it when the spec has a
// federation block.
func expectAgentReads(mc *mockclient.MockClient, namespace string, times int) {
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(&kargov1.KargoAgent{
		Name: "agt",
		Data: &kargov1.KargoAgentData{
			Namespace:  namespace,
			Federation: &kargov1.KargoAgentFederation{Enabled: true},
		},
	}, nil).Times(times)
}

// TestUpdate_Happy exercises the Update path end-to-end: resolve
// instance ID, translate spec, call ApplyKargoInstance with only the
// Agents slice populated.
func TestUpdate_Happy(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	expectAgentReads(mc, "akuity", 1)

	var capturedReq *kargov1.ApplyKargoInstanceRequest
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, req *kargov1.ApplyKargoInstanceRequest) error {
		capturedReq = req
		return nil
	}).Times(1)

	_, err := e.Update(context.Background(), a)
	require.NoError(t, err)
	require.NotNil(t, capturedReq)
	assert.Equal(t, "ki-1", capturedReq.GetId())
	require.Len(t, capturedReq.GetAgents(), 1)
}

// TestUpdate_ApplyErr covers the error path when ApplyKargoInstance
// fails.
func TestUpdate_ApplyErr(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	expectAgentReads(mc, "akuity", 1)
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(errors.New("boom")).Times(1)
	_, err := e.Update(context.Background(), a)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
}

func TestUpdate_InvalidArgument_Terminal(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	expectAgentReads(mc, "akuity", 1)
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(status.Error(codes.InvalidArgument, "invalid kargo agent config")).Times(1)
	_, err := e.Update(context.Background(), a)
	require.Error(t, err)
	assert.True(t, reason.IsTerminal(err),
		"InvalidArgument from ApplyKargoInstance must be reason.Terminal-classified, got %T %v", err, err)
}

func TestUpdate_PermissionDenied_Terminal(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	expectAgentReads(mc, "akuity", 1)
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(status.Error(codes.PermissionDenied, "Access to instance shared-inst is denied")).Times(1)
	_, err := e.Update(context.Background(), a)
	require.Error(t, err)
	assert.True(t, reason.IsTerminal(err),
		"PermissionDenied from ApplyKargoInstance must be reason.Terminal-classified so repeated bad remoteArgocd writes are cached")
}

func TestDriftSpec_AutoscalerResourceQuantitiesCompareSemantically(t *testing.T) {
	desired := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				AutoscalerConfig: &crossplanetypes.KargoAutoscalerConfig{
					KargoController: &crossplanetypes.KargoControllerAutoScalingConfig{
						ResourceMinimum: &crossplanetypes.KargoResources{Mem: "512Mi", Cpu: "250m"},
						ResourceMaximum: &crossplanetypes.KargoResources{Mem: "2Gi", Cpu: "1"},
					},
				},
			},
		},
	}
	observed := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				AutoscalerConfig: &crossplanetypes.KargoAutoscalerConfig{
					KargoController: &crossplanetypes.KargoControllerAutoScalingConfig{
						ResourceMinimum: &crossplanetypes.KargoResources{Mem: "0.50Gi", Cpu: "250m"},
						ResourceMaximum: &crossplanetypes.KargoResources{Mem: "2.00Gi", Cpu: "1000m"},
					},
				},
			},
		},
	}

	ok, err := driftSpec().UpToDate(context.Background(), &desired, &observed)
	require.NoError(t, err)
	assert.True(t, ok, "KargoAgent autoscaler quantity canonicalization must not create drift")
}

func TestDriftSpec_KustomizationSemanticEquivalence(t *testing.T) {
	desired := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				Kustomization: "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\ncommonAnnotations:\n  testing.akuity.io/row: \"3.4.4\"\n",
			},
		},
	}
	observed := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				Kustomization: "apiVersion: kustomize.config.k8s.io/v1beta1\ncommonAnnotations:\n  testing.akuity.io/row: 3.4.4\nkind: Kustomization\n",
			},
		},
	}

	ok, err := driftSpec().UpToDate(context.Background(), &desired, &observed)
	require.NoError(t, err)
	assert.True(t, ok, "KargoAgent kustomization YAML canonicalization must not create drift")
	assert.Equal(t, observed.KargoAgentSpec.Data.Kustomization, desired.KargoAgentSpec.Data.Kustomization)
}

func TestDriftSpec_UnknownKargoAgentSizeAdoptsObservedClamp(t *testing.T) {
	desired := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				Size: crossplanetypes.KargoAgentSize("xlarge"),
			},
		},
	}
	observed := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				Size: crossplanetypes.KargoAgentSize("small"),
			},
		},
	}

	ok, err := driftSpec().UpToDate(context.Background(), &desired, &observed)
	require.NoError(t, err)
	assert.True(t, ok, "unknown future KargoAgent sizes should not loop if the platform clamps them")
	assert.Equal(t, crossplanetypes.KargoAgentSize("small"), desired.KargoAgentSpec.Data.Size)
}

func TestDriftSpec_KnownKargoAgentSizeMismatchStillDrifts(t *testing.T) {
	desired := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				Size: crossplanetypes.KargoAgentSize("medium"),
			},
		},
	}
	observed := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				Size: crossplanetypes.KargoAgentSize("small"),
			},
		},
	}

	ok, err := driftSpec().UpToDate(context.Background(), &desired, &observed)
	require.NoError(t, err)
	assert.False(t, ok, "known KargoAgent size changes remain user-owned drift")
}

func TestDriftSpec_CustomKargoAgentSizeProjectsToLarge(t *testing.T) {
	desired := v1alpha1.KargoAgentParameters{
		Name: "agent-a",
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				Size:          crossplanetypes.KargoAgentSize("custom"),
				AkuityManaged: new(false),
				CustomAgentSizeConfig: &crossplanetypes.KargoAgentCustomAgentSizeConfig{
					KargoController: &crossplanetypes.KargoResources{
						Cpu: "1000m",
						Mem: "2Gi",
					},
				},
			},
		},
	}
	kustomization, err := generateKargoAgentCustomSizeKustomization("agent-a", desired.KargoAgentSpec.Data.CustomAgentSizeConfig, "")
	require.NoError(t, err)
	observed := v1alpha1.KargoAgentParameters{
		Name: "agent-a",
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				Size:          crossplanetypes.KargoAgentSize("large"),
				AkuityManaged: new(false),
				Kustomization: kustomization,
			},
		},
	}

	ok, err := driftSpec().UpToDate(context.Background(), &desired, &observed)
	require.NoError(t, err)
	assert.True(t, ok, "provider-side custom size must compare against the platform's large+kustomization projection")
}

func TestDriftSpec_PodInheritMetadataDesiredNilAdoptsObserved(t *testing.T) {
	desired := v1alpha1.KargoAgentParameters{}
	observed := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				PodInheritMetadata: new(true),
			},
		},
	}

	driftSpec().Normalize(&desired, &observed)

	require.NotNil(t, desired.KargoAgentSpec.Data.PodInheritMetadata)
	assert.True(t, *desired.KargoAgentSpec.Data.PodInheritMetadata)
}

func TestDriftSpec_PodInheritMetadataDesiredSetDoesNotAdoptObserved(t *testing.T) {
	desired := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				PodInheritMetadata: new(true),
			},
		},
	}
	observed := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				PodInheritMetadata: new(false),
			},
		},
	}

	driftSpec().Normalize(&desired, &observed)

	require.NotNil(t, desired.KargoAgentSpec.Data.PodInheritMetadata)
	assert.True(t, *desired.KargoAgentSpec.Data.PodInheritMetadata,
		"user-pinned podInheritMetadata must not be overwritten by observed drift")
}

func TestDriftSpec_AbsorbsAkuityManagedClampedFields(t *testing.T) {
	expiry := "2099-01-01T00:00:00Z"
	desired := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				AkuityManaged:         new(true),
				ArgocdNamespace:       "argocd2",
				TargetVersion:         "0.5.87",
				MaintenanceMode:       new(true),
				MaintenanceModeExpiry: &expiry,
			},
		},
	}
	observed := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				AkuityManaged:         new(true),
				ArgocdNamespace:       "",
				TargetVersion:         "0.5.88",
				MaintenanceMode:       new(false),
				MaintenanceModeExpiry: nil,
			},
		},
	}

	driftSpec().Normalize(&desired, &observed)

	assert.Empty(t, desired.KargoAgentSpec.Data.ArgocdNamespace,
		"akuityManaged ArgocdNamespace must adopt observed because the platform clears it on Update")
	assert.Equal(t, "0.5.88", desired.KargoAgentSpec.Data.TargetVersion,
		"akuityManaged TargetVersion must adopt observed because the ManagedAgent reconciler force-rotates it")
	require.NotNil(t, desired.KargoAgentSpec.Data.MaintenanceMode)
	assert.False(t, *desired.KargoAgentSpec.Data.MaintenanceMode,
		"MaintenanceMode must adopt observed because Apply does not route this field")
	assert.Nil(t, desired.KargoAgentSpec.Data.MaintenanceModeExpiry,
		"MaintenanceModeExpiry must adopt observed because Apply does not route this field")
}

func TestDriftSpec_SelfManagedKeepsArgocdNamespaceAndTargetVersion(t *testing.T) {
	desired := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				AkuityManaged:   new(false),
				ArgocdNamespace: "argocd2",
				TargetVersion:   "0.5.87",
			},
		},
	}
	observed := v1alpha1.KargoAgentParameters{
		KargoAgentSpec: crossplanetypes.KargoAgentSpec{
			Data: crossplanetypes.KargoAgentData{
				AkuityManaged:   new(false),
				ArgocdNamespace: "argocd",
				TargetVersion:   "0.5.88",
			},
		},
	}

	driftSpec().Normalize(&desired, &observed)

	assert.Equal(t, "argocd2", desired.KargoAgentSpec.Data.ArgocdNamespace,
		"self-managed ArgocdNamespace must keep user-pinned value")
	assert.Equal(t, "0.5.87", desired.KargoAgentSpec.Data.TargetVersion,
		"self-managed TargetVersion must keep user-pinned value")
}

func TestResolveWorkspaceFromParentUsesStatusFallback(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha1.SchemeBuilder.AddToScheme(scheme))
	parent := &v1alpha1.KargoInstance{
		ObjectMeta: metav1.ObjectMeta{Name: "ki-ref", Namespace: "ns"},
	}
	parent.Status.AtProvider.Workspace = "ws-cached-id"
	e := &external{ExternalClient: base.ExternalClient{
		Kube:   fake.NewClientBuilder().WithScheme(scheme).WithObjects(parent).Build(),
		Logger: logging.NewNopLogger(),
	}}
	a := newAgent()
	a.Spec.ForProvider.KargoInstanceID = ""
	a.Spec.ForProvider.KargoInstanceRef = &v1alpha1.LocalReference{Name: "ki-ref"}

	got := e.resolveWorkspaceFromParent(context.Background(), a)
	assert.Equal(t, "ws-cached-id", got)
}

// TestObserve_ProvisioningWait covers the short-circuit: the Kargo
// instance is still bootstrapping, so fetchAgent returns
// ProvisioningWait and Observe reports Unavailable + UpToDate to park
// the reconcile without escalating to ReconcileError.
func TestObserve_ProvisioningWait(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
		Return(nil, provisioningWaitErr()).Times(1)

	obs, err := e.Observe(context.Background(), a)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	assert.True(t, obs.ResourceUpToDate)
	got := a.Status.GetCondition(xpv2.TypeReady)
	assert.Equal(t, xpv2.Unavailable().Type, got.Type)
	assert.Equal(t, xpv2.Unavailable().Status, got.Status)
	assert.Equal(t, xpv2.Unavailable().Reason, got.Reason)
}

// TestObserve_GenericErrPropagates covers fetchAgent's non-transient
// error branch.
func TestObserve_GenericErrPropagates(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	meta.SetExternalName(a, "agt")
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
		Return(nil, errors.New("boom")).Times(1)
	_, err := e.Observe(context.Background(), a)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
}

func newExtWithInstance(t *testing.T, instance *v1alpha1.Instance) (*external, *mockclient.MockClient) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha1.SchemeBuilder.AddToScheme(scheme))
	kube := fake.NewClientBuilder().WithScheme(scheme)
	if instance != nil {
		kube = kube.WithObjects(instance)
	}
	e, mc := newExt(t)
	e.Kube = kube.Build()
	return e, mc
}

func newArgocdInstance(statusID string) *v1alpha1.Instance {
	i := &v1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "argocd", Namespace: "ns"}}
	i.Spec.ForProvider.Name = "argocd-name"
	i.Status.AtProvider.ID = statusID
	return i
}

func TestResolveRemoteArgocd_NoRefLeavesRemoteArgocdEmpty(t *testing.T) {
	e, _ := newExtWithInstance(t, nil)
	a := newAgent()
	require.NoError(t, e.resolveRemoteArgocd(context.Background(), a))
	assert.Empty(t, a.Spec.ForProvider.KargoAgentSpec.Data.RemoteArgocd)
}

func TestResolveRemoteArgocd_ExplicitRemoteArgocdWinsOverRef(t *testing.T) {
	e, _ := newExtWithInstance(t, newArgocdInstance("status-id"))
	a := newAgent()
	a.Spec.ForProvider.KargoAgentSpec.Data.RemoteArgocd = "explicit-id"
	a.Spec.ForProvider.RemoteArgocdRef = &v1alpha1.LocalReference{Name: "argocd"}
	require.NoError(t, e.resolveRemoteArgocd(context.Background(), a))
	assert.Equal(t, "explicit-id", a.Spec.ForProvider.KargoAgentSpec.Data.RemoteArgocd)
}

func TestResolveRemoteArgocd_RefResolvesFromInstanceStatus(t *testing.T) {
	e, _ := newExtWithInstance(t, newArgocdInstance("status-id"))
	a := newAgent()
	a.Spec.ForProvider.RemoteArgocdRef = &v1alpha1.LocalReference{Name: "argocd"}
	require.NoError(t, e.resolveRemoteArgocd(context.Background(), a))
	assert.Equal(t, "status-id", a.Spec.ForProvider.KargoAgentSpec.Data.RemoteArgocd)
}

func TestResolveRemoteArgocd_RefFallsBackToAkuityAPI(t *testing.T) {
	e, mc := newExtWithInstance(t, newArgocdInstance(""))
	mc.EXPECT().GetInstance(gomock.Any(), "argocd-name").Return(&argocdv1.Instance{Id: "api-id"}, nil)
	a := newAgent()
	a.Spec.ForProvider.RemoteArgocdRef = &v1alpha1.LocalReference{Name: "argocd"}
	require.NoError(t, e.resolveRemoteArgocd(context.Background(), a))
	assert.Equal(t, "api-id", a.Spec.ForProvider.KargoAgentSpec.Data.RemoteArgocd)
}

func TestResolveRemoteArgocd_MissingInstanceFails(t *testing.T) {
	e, _ := newExtWithInstance(t, nil)
	a := newAgent()
	a.Spec.ForProvider.RemoteArgocdRef = &v1alpha1.LocalReference{Name: "argocd"}
	require.Error(t, e.resolveRemoteArgocd(context.Background(), a))
	assert.Empty(t, a.Spec.ForProvider.KargoAgentSpec.Data.RemoteArgocd)
}

func TestResolveRemoteArgocd_AkuityAPIErrorFails(t *testing.T) {
	e, mc := newExtWithInstance(t, newArgocdInstance(""))
	mc.EXPECT().GetInstance(gomock.Any(), "argocd-name").Return(nil, errors.New("boom"))
	a := newAgent()
	a.Spec.ForProvider.RemoteArgocdRef = &v1alpha1.LocalReference{Name: "argocd"}
	require.Error(t, e.resolveRemoteArgocd(context.Background(), a))
	assert.Empty(t, a.Spec.ForProvider.KargoAgentSpec.Data.RemoteArgocd)
}

func TestResolveRemoteArgocd_InstanceWithoutAkuityIDFails(t *testing.T) {
	e, mc := newExtWithInstance(t, newArgocdInstance(""))
	mc.EXPECT().GetInstance(gomock.Any(), "argocd-name").Return(&argocdv1.Instance{}, nil)
	a := newAgent()
	a.Spec.ForProvider.RemoteArgocdRef = &v1alpha1.LocalReference{Name: "argocd"}
	require.Error(t, e.resolveRemoteArgocd(context.Background(), a))
	assert.Empty(t, a.Spec.ForProvider.KargoAgentSpec.Data.RemoteArgocd)
}

// TestObserve_RemoteArgocdRefUpToDate: the reference is MR-local, so an
// agent whose remoteArgocd matches the referenced Instance is up to date
// instead of being reapplied every poll.
func TestObserve_RemoteArgocdRefUpToDate(t *testing.T) {
	e, mc := newExtWithInstance(t, newArgocdInstance("argocd-id"))
	a := newAgent()
	a.Spec.ForProvider.RemoteArgocdRef = &v1alpha1.LocalReference{Name: "argocd"}
	meta.SetExternalName(a, "agt")
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(&kargov1.KargoAgent{
		Id:                   "ag-1",
		Name:                 "agt",
		Data:                 &kargov1.KargoAgentData{RemoteArgocd: "argocd-id"},
		ReconciliationStatus: &reconv1.Status{Code: reconv1.StatusCode_STATUS_CODE_SUCCESSFUL},
		HealthStatus:         &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil).Times(1)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "ki-1", "").
		Return(&kargov1.ExportKargoInstanceResponse{
			Agents: []*structpb.Struct{mustKargoAgentStruct(t, map[string]any{
				"size":         "small",
				"remoteArgocd": "argocd-id",
			})},
		}, nil).Times(1)

	obs, err := e.Observe(context.Background(), a)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	assert.True(t, obs.ResourceUpToDate)
}

// TestObserve_DeletingSkipsRemoteArgocdRef: deleting an agent must not
// depend on the referenced Instance, which may already be gone.
func TestObserve_DeletingSkipsRemoteArgocdRef(t *testing.T) {
	e, mc := newExtWithInstance(t, nil)
	a := newAgent()
	a.Spec.ForProvider.RemoteArgocdRef = &v1alpha1.LocalReference{Name: "argocd"}
	now := metav1.Now()
	a.SetDeletionTimestamp(&now)
	meta.SetExternalName(a, "agt")
	mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(&kargov1.KargoAgent{
		Id:                   "ag-1",
		Name:                 "agt",
		Data:                 &kargov1.KargoAgentData{},
		ReconciliationStatus: &reconv1.Status{Code: reconv1.StatusCode_STATUS_CODE_SUCCESSFUL},
		HealthStatus:         &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
	}, nil).Times(1)
	mc.EXPECT().ExportKargoInstance(gomock.Any(), "ki-1", "").
		Return(&kargov1.ExportKargoInstanceResponse{}, nil).Times(1)

	obs, err := e.Observe(context.Background(), a)
	require.NoError(t, err)
	assert.True(t, obs.ResourceExists)
	assert.Empty(t, a.Spec.ForProvider.KargoAgentSpec.Data.RemoteArgocd)
}

func TestDriftSpec_Federation(t *testing.T) {
	const jwks = `{"keys":[{"kty":"RSA","kid":"a","n":"AQAB","e":"AQAB"}]}`
	params := func(f *crossplanetypes.KargoAgentFederation) v1alpha1.KargoAgentParameters {
		return v1alpha1.KargoAgentParameters{
			KargoAgentSpec: crossplanetypes.KargoAgentSpec{Data: crossplanetypes.KargoAgentData{Federation: f}},
		}
	}
	// Export leaves enabled out.
	exported := &crossplanetypes.KargoAgentFederation{
		Issuer: "https://issuer.example", Jwks: jwks, PromotionServiceAccounts: []string{"a", "b"},
	}

	testCases := map[string]struct {
		desired  *crossplanetypes.KargoAgentFederation
		observed *crossplanetypes.KargoAgentFederation
		upToDate bool
	}{
		"unset, enabled on the platform": {
			observed: exported,
			upToDate: true,
		},
		"set with enabled, exported without": {
			desired: &crossplanetypes.KargoAgentFederation{
				Enabled: new(true), Issuer: "https://issuer.example", Jwks: jwks, PromotionServiceAccounts: []string{"a", "b"},
			},
			observed: exported,
			upToDate: true,
		},
		"jwks formatted differently, accounts in another order": {
			desired: &crossplanetypes.KargoAgentFederation{
				Issuer:                   "https://issuer.example",
				Jwks:                     `{ "keys": [ {"e":"AQAB","n":"AQAB","kid":"a","kty":"RSA"} ] }`,
				PromotionServiceAccounts: []string{"b", "a"},
			},
			observed: exported,
			upToDate: true,
		},
		"set, not enabled on the platform": {
			desired: &crossplanetypes.KargoAgentFederation{Issuer: "https://issuer.example", Jwks: jwks},
		},
		"different accounts": {
			desired: &crossplanetypes.KargoAgentFederation{
				Issuer: "https://issuer.example", Jwks: jwks, PromotionServiceAccounts: []string{"a"},
			},
			observed: exported,
		},
		"enabled false": {
			desired: &crossplanetypes.KargoAgentFederation{
				Enabled: new(false), Issuer: "https://issuer.example", Jwks: jwks, PromotionServiceAccounts: []string{"a", "b"},
			},
			observed: exported,
		},
		"only enabled false, not enabled on the platform": {
			desired: &crossplanetypes.KargoAgentFederation{Enabled: new(false)},
		},
		"only enabled false, enabled on the platform": {
			desired:  &crossplanetypes.KargoAgentFederation{Enabled: new(false)},
			observed: exported,
		},
		"accounts that are equal as quantities": {
			desired: &crossplanetypes.KargoAgentFederation{
				Issuer: "https://issuer.example", Jwks: jwks, PromotionServiceAccounts: []string{"01", "b"},
			},
			observed: &crossplanetypes.KargoAgentFederation{
				Issuer: "https://issuer.example", Jwks: jwks, PromotionServiceAccounts: []string{"1", "b"},
			},
		},
		"empty account list, none stored": {
			desired:  &crossplanetypes.KargoAgentFederation{Issuer: "https://issuer.example", Jwks: jwks, PromotionServiceAccounts: []string{}},
			observed: &crossplanetypes.KargoAgentFederation{Issuer: "https://issuer.example", Jwks: jwks},
			upToDate: true,
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			desired, observed := params(tc.desired), params(tc.observed)
			ok, err := driftSpec().UpToDate(context.Background(), &desired, &observed)
			require.NoError(t, err)
			assert.Equal(t, tc.upToDate, ok)
		})
	}
}

// TestUpdate_FederationInRequest covers the block that Update sends. enabled
// has to arrive as written: the platform rejects false, and a request that
// dropped it would turn federation on instead.
func TestUpdate_FederationInRequest(t *testing.T) {
	const jwks = `{"keys":[{"kty":"RSA","kid":"a","n":"AQAB","e":"AQAB"}]}`
	testCases := map[string]struct {
		federation *crossplanetypes.KargoAgentFederation
		want       map[string]any
	}{
		"unset": {},
		"enabled left out": {
			federation: &crossplanetypes.KargoAgentFederation{
				Issuer: "https://issuer.example", Jwks: jwks, PromotionServiceAccounts: []string{"ns:a"},
			},
			want: map[string]any{
				"issuer": "https://issuer.example", "jwks": jwks, "promotionServiceAccounts": []any{"ns:a"},
			},
		},
		"enabled true": {
			federation: &crossplanetypes.KargoAgentFederation{
				Enabled: new(true), Issuer: "https://issuer.example", JwksUrl: "https://issuer.example/keys",
			},
			want: map[string]any{"enabled": true, "issuer": "https://issuer.example", "jwksUrl": "https://issuer.example/keys"},
		},
		"enabled false": {
			federation: &crossplanetypes.KargoAgentFederation{Enabled: new(false), Issuer: "https://issuer.example", Jwks: jwks},
			want:       map[string]any{"enabled": false, "issuer": "https://issuer.example", "jwks": jwks},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			e, mc := newExt(t)
			a := newAgent()
			a.Spec.ForProvider.KargoAgentSpec.Data.Federation = tc.federation
			meta.SetExternalName(a, "agt")
			reads := 1
			if tc.federation != nil {
				reads = 2
			}
			expectAgentReads(mc, "akuity", reads)

			var req *kargov1.ApplyKargoInstanceRequest
			mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r *kargov1.ApplyKargoInstanceRequest) error {
				req = r
				return nil
			}).Times(1)

			_, err := e.Update(context.Background(), a)
			require.NoError(t, err)
			require.Len(t, req.GetAgents(), 1)
			got, found, err := unstructured.NestedMap(req.GetAgents()[0].AsMap(), "spec", "data", "federation")
			require.NoError(t, err)
			assert.Equal(t, tc.want != nil, found)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestObserve_Federation covers Observe with the observed spec taken from
// Export, and from Get when Export is unavailable.
func TestObserve_Federation(t *testing.T) {
	const jwks = `{"keys":[{"kty":"RSA","kid":"a","n":"AQAB","e":"AQAB"}]}`
	stored := &kargov1.KargoAgentFederation{
		Enabled: true, Issuer: "https://issuer.example", Jwks: jwks, PromotionServiceAccounts: []string{"ns:a", "ns:b"},
	}
	// Export leaves enabled out.
	exported := map[string]any{
		"issuer": "https://issuer.example", "jwks": jwks, "promotionServiceAccounts": []any{"ns:a", "ns:b"},
	}
	block := func(enabled *bool) *crossplanetypes.KargoAgentFederation {
		return &crossplanetypes.KargoAgentFederation{
			Enabled:                  enabled,
			Issuer:                   "https://issuer.example",
			Jwks:                     `{ "keys": [ {"e":"AQAB","n":"AQAB","kid":"a","kty":"RSA"} ] }`,
			PromotionServiceAccounts: []string{"ns:b", "ns:a"},
		}
	}

	testCases := map[string]struct {
		desired   *crossplanetypes.KargoAgentFederation
		federated bool
		upToDate  bool
	}{
		"a block added to an agent that is not federated": {desired: block(nil)},
		"the stored block matches":                        {desired: block(new(true)), federated: true, upToDate: true},
		"unset, federated on the platform":                {federated: true, upToDate: true},
		"enabled false":                                   {desired: block(new(false)), federated: true},
	}
	for name, tc := range testCases {
		for _, source := range []string{"export", "get"} {
			t.Run(name+" from "+source, func(t *testing.T) {
				e, mc := newExt(t)
				a := newAgent()
				a.Spec.ForProvider.KargoAgentSpec.Data = crossplanetypes.KargoAgentData{Federation: tc.desired}
				meta.SetExternalName(a, "agt")

				agent := &kargov1.KargoAgent{
					Id:                   "ag-1",
					Name:                 "agt",
					Data:                 &kargov1.KargoAgentData{},
					ReconciliationStatus: &reconv1.Status{Code: reconv1.StatusCode_STATUS_CODE_SUCCESSFUL},
					HealthStatus:         &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
				}
				data := map[string]any{}
				if tc.federated {
					agent.Data.Federation = stored
					data["federation"] = exported
				}
				mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(agent, nil).Times(1)
				export := mc.EXPECT().ExportKargoInstance(gomock.Any(), "ki-1", "").Times(1)
				if source == "export" {
					export.Return(&kargov1.ExportKargoInstanceResponse{
						Agents: []*structpb.Struct{mustKargoAgentStruct(t, data)},
					}, nil)
				} else {
					export.Return(nil, errors.New("export down"))
				}

				obs, err := e.Observe(context.Background(), a)
				require.NoError(t, err)
				assert.Equal(t, tc.upToDate, obs.ResourceUpToDate)
				if tc.federated {
					require.NotNil(t, a.Status.AtProvider.KargoAgentSpec.Data.Federation)
					assert.Equal(t, "https://issuer.example", a.Status.AtProvider.KargoAgentSpec.Data.Federation.Issuer)
				}
			})
		}
	}
}

// TestUpdate_KeepsStoredNamespace covers an agent whose spec leaves the
// namespace empty. The platform reads an empty namespace as the default one,
// and once the same write enables federation the agent cannot be moved back.
func TestUpdate_KeepsStoredNamespace(t *testing.T) {
	update := func(t *testing.T, a *v1alpha1.KargoAgent, mc *mockclient.MockClient, e *external) string {
		t.Helper()
		a.Spec.ForProvider.KargoAgentSpec.Data.Federation = &crossplanetypes.KargoAgentFederation{Issuer: "https://issuer.example"}
		meta.SetExternalName(a, "agt")
		var req *kargov1.ApplyKargoInstanceRequest
		mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r *kargov1.ApplyKargoInstanceRequest) error {
			req = r
			return nil
		}).Times(1)
		_, err := e.Update(context.Background(), a)
		require.NoError(t, err)
		require.Len(t, req.GetAgents(), 1)
		namespace, _, err := unstructured.NestedString(req.GetAgents()[0].AsMap(), "metadata", "namespace")
		require.NoError(t, err)
		return namespace
	}

	t.Run("empty in the spec", func(t *testing.T) {
		e, mc := newExt(t)
		a := newAgent()
		expectAgentReads(mc, "team-kargo", 2)
		assert.Equal(t, "team-kargo", update(t, a, mc, e))
		assert.Empty(t, a.Spec.ForProvider.Namespace, "the spec is left as written")
	})

	t.Run("set in the spec", func(t *testing.T) {
		e, mc := newExt(t)
		a := newAgent()
		a.Spec.ForProvider.Namespace = "other"
		expectAgentReads(mc, "other", 1)
		assert.Equal(t, "other", update(t, a, mc, e))
	})

	t.Run("the stored namespace cannot be read", func(t *testing.T) {
		e, mc := newExt(t)
		a := newAgent()
		meta.SetExternalName(a, "agt")
		mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(nil, errors.New("unavailable")).Times(1)
		_, err := e.Update(context.Background(), a)
		require.Error(t, err, "nothing is applied")
	})
}

// TestUpdate_FederationRejectionIsRetried covers a rejection that can pass
// later with the same request, such as signing keys that cannot be fetched.
func TestUpdate_FederationRejectionIsRetried(t *testing.T) {
	e, mc := newExt(t)
	e.TerminalWrites = base.NewTerminalWriteGuard()
	a := newAgent()
	a.Spec.ForProvider.Namespace = "akuity"
	a.Spec.ForProvider.KargoAgentSpec.Data.Federation = &crossplanetypes.KargoAgentFederation{Issuer: "https://issuer.example"}
	meta.SetExternalName(a, "agt")
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(status.Error(codes.InvalidArgument, "invalid agent federation settings: invalid oidc issuer: jwks unreachable")).Times(1)
	_, err := e.Update(context.Background(), a)
	require.Error(t, err)
	assert.False(t, reason.IsTerminal(err))
	assert.False(t, e.HasTerminalWriteResource(a, v1alpha1.KargoAgentGroupVersionKind), "the failure is not cached")
}

// TestCreate_FederationNotStored covers a platform from before agent
// federation: it accepts the block and drops it. Create must stop before it
// installs manifests, which would hold a static token.
func TestCreate_FederationNotStored(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	a.Spec.ForProvider.EnableInClusterKubeConfig = true
	a.Spec.ForProvider.KargoAgentSpec.Data.Federation = &crossplanetypes.KargoAgentFederation{Issuer: "https://issuer.example"}

	gomock.InOrder(
		mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
			Return(nil, reason.AsNotFound(errors.New("not found"))),
		mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).Return(nil),
		mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
			Return(&kargov1.KargoAgent{Name: "agt", Data: &kargov1.KargoAgentData{}}, nil),
		mc.EXPECT().DeleteKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(nil),
	)

	_, err := e.Create(context.Background(), a)
	require.ErrorIs(t, err, base.ErrFederationNotStored)
	assert.True(t, reason.IsTerminal(err))
	assert.Empty(t, meta.GetExternalName(a))
}

func TestCreate_FederationStored(t *testing.T) {
	e, mc := newExt(t)
	a := newAgent()
	a.Spec.ForProvider.KargoAgentSpec.Data.Federation = &crossplanetypes.KargoAgentFederation{Issuer: "https://issuer.example"}

	gomock.InOrder(
		mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
			Return(nil, reason.AsNotFound(errors.New("not found"))),
		mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).Return(nil),
		mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").Return(&kargov1.KargoAgent{
			Name: "agt",
			Data: &kargov1.KargoAgentData{Federation: &kargov1.KargoAgentFederation{Enabled: true, Issuer: "https://issuer.example"}},
		}, nil),
	)

	_, err := e.Create(context.Background(), a)
	require.NoError(t, err)
	assert.Equal(t, "agt", meta.GetExternalName(a))
}

// TestUpdate_FederationEditIsTerminal covers an edit to a stored federation
// block. The platform never accepts it, so the same Apply must not be sent on
// every retry.
func TestUpdate_FederationEditIsTerminal(t *testing.T) {
	e, mc := newExt(t)
	e.TerminalWrites = base.NewTerminalWriteGuard()
	a := newAgent()
	a.Spec.ForProvider.Namespace = "akuity"
	a.Spec.ForProvider.KargoAgentSpec.Data.Federation = &crossplanetypes.KargoAgentFederation{Issuer: "https://other.example"}
	meta.SetExternalName(a, "agt")
	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		Return(status.Error(codes.FailedPrecondition, "agent federation cannot be changed or disabled once enabled; delete the cluster and register it again")).Times(1)
	_, err := e.Update(context.Background(), a)
	require.Error(t, err)
	assert.True(t, reason.IsTerminal(err))
	assert.True(t, e.HasTerminalWriteResource(a, v1alpha1.KargoAgentGroupVersionKind), "the failure is cached")
}

// TestUpdate_FederationNotStored covers a platform from before agent
// federation, which accepts the block and drops it. Update must report it
// instead of applying the block again on every poll.
func TestUpdate_FederationNotStored(t *testing.T) {
	e, mc := newExt(t)
	e.TerminalWrites = base.NewTerminalWriteGuard()
	a := newAgent()
	a.Spec.ForProvider.Namespace = "akuity"
	a.Spec.ForProvider.KargoAgentSpec.Data.Federation = &crossplanetypes.KargoAgentFederation{Issuer: "https://issuer.example"}
	meta.SetExternalName(a, "agt")
	gomock.InOrder(
		mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).Return(nil),
		mc.EXPECT().GetKargoInstanceAgent(gomock.Any(), "ki-1", "agt").
			Return(&kargov1.KargoAgent{Name: "agt", Data: &kargov1.KargoAgentData{Namespace: "akuity"}}, nil),
	)
	_, err := e.Update(context.Background(), a)
	require.ErrorIs(t, err, base.ErrFederationNotStored)
	assert.True(t, reason.IsTerminal(err))
	assert.True(t, e.HasTerminalWriteResource(a, v1alpha1.KargoAgentGroupVersionKind), "the failure is cached")
}
