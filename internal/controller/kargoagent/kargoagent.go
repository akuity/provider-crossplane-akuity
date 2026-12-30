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

// Package kargoagent reconciles KargoAgent managed resources. It drives
// the Akuity Kargo-plane agent endpoints and installs Akuity-generated
// agent manifests onto managed clusters.
package kargoagent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/ratelimiter"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	k8stypes "k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	sigsyaml "sigs.k8s.io/yaml"

	kargov1 "github.com/akuity/api-client-go/pkg/api/gen/kargo/v1"
	"github.com/akuityio/provider-crossplane-akuity/apis/core/v1alpha1"
	apisv1alpha1 "github.com/akuityio/provider-crossplane-akuity/apis/v1alpha1"
	"github.com/akuityio/provider-crossplane-akuity/internal/clients/akuity"
	"github.com/akuityio/provider-crossplane-akuity/internal/clients/kube"
	"github.com/akuityio/provider-crossplane-akuity/internal/controller/base"
	"github.com/akuityio/provider-crossplane-akuity/internal/event"
	"github.com/akuityio/provider-crossplane-akuity/internal/reason"
	akuitytypes "github.com/akuityio/provider-crossplane-akuity/internal/types/generated/akuity/v1alpha1"
	generated "github.com/akuityio/provider-crossplane-akuity/internal/types/generated/crossplane/v1alpha1"
	"github.com/akuityio/provider-crossplane-akuity/internal/types/observation"
)

// driftSpec is the KargoAgent drift-detection recipe. The shared
// DriftSpec contributes utilcmp.EquateEmpty() so nil-vs-empty
// collections resolve equal.
//
// Normalize absorbs server defaults on optional spec fields. Namespace,
// Size, ArgocdNamespace, and TargetVersion all come back populated from
// the Akuity gateway even when the CR omits them. Without this normalize,
// every poll sees desired="" vs observed=<default> and fires
// ApplyKargoInstance wastefully; the server Equals() short-circuits the
// DB generation bump, but the local counter still advances 1/poll.
//
// AkuityManaged is server-authority after create. The create path
// persists whatever the client sends, but update copies the existing DB
// value and ignores incoming changes. Without normalization, a
// post-create flip to true on a row created with false produces
// desired=&true vs observed=nil (proto3 bool, omitempty wire, nil
// *bool), drift fires every poll, ApplyKargoInstance hits 1/poll, and
// the guarded SQL trigger keeps DB gen frozen. Copy observed into
// desired so the pair matches the server-retained value; Normalize only
// runs on Observe, so the user's create-time AkuityManaged still writes
// through unchanged.
//
// TargetVersion is server-defaulted to the latest agent version when
// the CR leaves it empty. Same shape as ArgocdNamespace: inherit
// observed when desired is empty so unset does not round-trip as
// perpetual drift.
//
// MaintenanceMode and MaintenanceModeExpiry are not writable through the
// Apply pipeline at all — the platform exposes a dedicated
// SetAgentMaintenanceMode RPC and the Apply→Update path silently drops
// these fields when persisting the agent row. Adopt observed
// unconditionally so a user-pinned value does not drift-flap forever.
//
// On akuityManaged=true agents, the platform also clamps ArgocdNamespace
// (cleared when remoteArgocd is set or akuityManaged is true) and
// TargetVersion (a separate ManagedAgent reconciler force-rotates the
// row to the latest supported agent patch on every cycle). User-pinned
// non-empty values for these two fields drift-flap forever on managed
// agents because the existing empty-only absorb does not catch them.
// Adopt observed for these two whenever the agent is akuityManaged so
// drift detection short-circuits, leaving the user's pinned values on
// self-managed agents (where they actually round-trip) untouched.
func driftSpec() base.DriftSpec[v1alpha1.KargoAgentParameters] {
	return base.DriftSpec[v1alpha1.KargoAgentParameters]{
		Normalize: normalizeKargoAgentParameters,
		Exact: []func(desired, observed *v1alpha1.KargoAgentParameters) bool{
			func(desired, observed *v1alpha1.KargoAgentParameters) bool {
				return federationUpToDate(desired.KargoAgentSpec.Data.Federation, observed.KargoAgentSpec.Data.Federation)
			},
		},
	}
}

func normalizeKargoAgentParameters(desired, observed *v1alpha1.KargoAgentParameters) {
	if desired == nil || observed == nil {
		return
	}
	absorbKargoAgentScalarDefaults(desired, observed)
	desired.KargoAgentSpec.Data.AkuityManaged = observed.KargoAgentSpec.Data.AkuityManaged
	absorbServerClamps(desired, observed)
	// Custom is a provider-side convenience. The platform stores it as
	// a large agent plus generated Kustomize patches, so compare the
	// projected desired shape against Export/Get.
	_ = projectCustomKargoAgentSize(desired.Name, &desired.KargoAgentSpec.Data)
	absorbKargoAgentSizeClamp(desired, observed)
	absorbKargoAgentKustomizationRender(desired, observed)
	// Optional pointer fields inherit server defaults only when the user
	// omitted them. If a user pins one and the gateway fails to echo/apply
	// it, keep the drift visible instead of silently masking a provider or
	// platform write-path bug.
	normalizePtrField(
		&desired.KargoAgentSpec.Data.PodInheritMetadata,
		&observed.KargoAgentSpec.Data.PodInheritMetadata,
	)
	normalizePtrField(
		&desired.KargoAgentSpec.Data.AutoscalerConfig,
		&observed.KargoAgentSpec.Data.AutoscalerConfig,
	)
	absorbKargoAgentFederation(&desired.KargoAgentSpec.Data, &observed.KargoAgentSpec.Data)
}

// absorbKargoAgentFederation hides a block that needs no Apply from the
// comparison that follows, which would otherwise report the differences
// federationUpToDate accepts.
func absorbKargoAgentFederation(desired, observed *generated.KargoAgentData) {
	if federationUpToDate(desired.Federation, observed.Federation) {
		desired.Federation = observed.Federation
	}
}

// federationUpToDate reports whether the desired block needs no Apply. Any
// other difference is drift, and the platform rejects it because a federation
// block cannot change once stored.
func federationUpToDate(desired, observed *generated.KargoAgentFederation) bool {
	switch {
	case desired == nil:
		// Unset: the platform keeps the stored block when Apply carries none.
		return true
	case observed == nil:
		return false
	case desired.Enabled != nil && !*desired.Enabled:
		// A stored block is enabled. Export leaves enabled out, Get sets it.
		return false
	}
	// The platform stores jwks as parsed JSON, so it comes back with
	// different formatting and key order. It compares the promotion
	// accounts as a set.
	return desired.Issuer == observed.Issuer &&
		desired.JwksUrl == observed.JwksUrl &&
		base.JSONEquivalent(desired.Jwks, observed.Jwks) &&
		sameStringSet(desired.PromotionServiceAccounts, observed.PromotionServiceAccounts)
}

func sameStringSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func absorbKargoAgentScalarDefaults(desired, observed *v1alpha1.KargoAgentParameters) {
	if desired.Namespace == "" {
		desired.Namespace = observed.Namespace
	}
	if desired.KargoAgentSpec.Data.Size == "" {
		desired.KargoAgentSpec.Data.Size = observed.KargoAgentSpec.Data.Size
	}
	if desired.KargoAgentSpec.Data.ArgocdNamespace == "" {
		desired.KargoAgentSpec.Data.ArgocdNamespace = observed.KargoAgentSpec.Data.ArgocdNamespace
	}
	if desired.KargoAgentSpec.Data.TargetVersion == "" {
		desired.KargoAgentSpec.Data.TargetVersion = observed.KargoAgentSpec.Data.TargetVersion
	}
}

func absorbKargoAgentSizeClamp(desired, observed *v1alpha1.KargoAgentParameters) {
	if !knownKargoAgentSize(string(desired.KargoAgentSpec.Data.Size)) &&
		observed.KargoAgentSpec.Data.Size != "" &&
		desired.KargoAgentSpec.Data.Size != observed.KargoAgentSpec.Data.Size {
		desired.KargoAgentSpec.Data.Size = observed.KargoAgentSpec.Data.Size
	}
}

func absorbKargoAgentKustomizationRender(desired, observed *v1alpha1.KargoAgentParameters) {
	// Kustomization round-trips as YAML text. The platform may re-render
	// equivalent YAML with a different key order, scalar quoting, or
	// trailing newline. Collapse semantic equality so the controller does
	// not re-Apply every poll for equivalent manifests.
	if kargoAgentKustomizationEquivalent(
		desired.KargoAgentSpec.Data.Kustomization,
		observed.KargoAgentSpec.Data.Kustomization,
	) &&
		desired.KargoAgentSpec.Data.Kustomization !=
			observed.KargoAgentSpec.Data.Kustomization {
		desired.KargoAgentSpec.Data.Kustomization = observed.KargoAgentSpec.Data.Kustomization
	}
}

func knownKargoAgentSize(size string) bool {
	switch size {
	case "", "small", "medium", "large", "auto":
		return true
	default:
		return false
	}
}

// absorbServerClamps adopts observed for fields the platform either
// silently drops on Apply or rotates out-of-band, so user-pinned values
// stop fighting the platform.
//
//   - MaintenanceMode and MaintenanceModeExpiry: the Apply→Update pipeline
//     never persists these — they route only through SetAgentMaintenanceMode.
//   - ArgocdNamespace and TargetVersion (akuityManaged only): platform
//     clears ArgocdNamespace on Update when akuityManaged is true, and a
//     separate ManagedAgent reconciler force-rotates TargetVersion to the
//     latest supported patch.
func absorbServerClamps(desired, observed *v1alpha1.KargoAgentParameters) {
	desired.KargoAgentSpec.Data.MaintenanceMode = observed.KargoAgentSpec.Data.MaintenanceMode
	desired.KargoAgentSpec.Data.MaintenanceModeExpiry = observed.KargoAgentSpec.Data.MaintenanceModeExpiry
	if observed.KargoAgentSpec.Data.AkuityManaged == nil ||
		!*observed.KargoAgentSpec.Data.AkuityManaged {
		return
	}
	desired.KargoAgentSpec.Data.ArgocdNamespace = observed.KargoAgentSpec.Data.ArgocdNamespace
	desired.KargoAgentSpec.Data.TargetVersion = observed.KargoAgentSpec.Data.TargetVersion
}

func normalizePtrField[T any](desired, observed **T) {
	if desired == nil || observed == nil {
		return
	}
	if *desired == nil && *observed != nil {
		*desired = *observed
	}
}

func kargoAgentKustomizationEquivalent(a, b string) bool {
	if a == b {
		return true
	}
	if strings.TrimRight(a, "\n") == strings.TrimRight(b, "\n") {
		return true
	}
	aEmpty, aEmptyErr := isEmptyKargoAgentKustomization(a)
	bEmpty, bEmptyErr := isEmptyKargoAgentKustomization(b)
	if aEmptyErr == nil && bEmptyErr == nil && aEmpty && bEmpty {
		return true
	}
	aRaw, aErr := kargoAgentKustomizationRaw(a)
	bRaw, bErr := kargoAgentKustomizationRaw(b)
	if aErr != nil || bErr != nil {
		return false
	}
	return bytes.Equal(aRaw, bRaw)
}

func kargoAgentKustomizationRaw(s string) ([]byte, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	raw, err := sigsyaml.YAMLToJSON([]byte(s))
	if err != nil {
		return nil, err
	}
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	return raw, nil
}

func isEmptyKargoAgentKustomization(s string) (bool, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return true, nil
	}
	raw, err := kargoAgentKustomizationRaw(s)
	if err != nil {
		return false, err
	}
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		return false, err
	}
	for k := range top {
		if k == "apiVersion" || k == "kind" {
			continue
		}
		return false, nil
	}
	return true, nil
}

// Setup registers the controller with the manager.
func Setup(mgr ctrl.Manager, o controller.Options) error {
	name := managed.ControllerName(v1alpha1.KargoAgentGroupKind)
	logger := o.Logger.WithValues("controller", name)
	recorder := event.NewRecorder(mgr, name)

	allowLocalKubeconfigCredentials := o.Features.Enabled(kube.FeatureLocalKubeconfigCredentials)
	conn := &base.Connector[*v1alpha1.KargoAgent]{
		Kube:      mgr.GetClient(),
		Usage:     resource.NewLegacyProviderConfigUsageTracker(mgr.GetClient(), &apisv1alpha1.ProviderConfigUsage{}),
		Logger:    logger,
		Recorder:  recorder,
		NewClient: base.DefaultClientFactory,
		Build: func(ac akuity.Client, kube client.Client, l logging.Logger, r event.Recorder) managed.TypedExternalClient[*v1alpha1.KargoAgent] {
			return &external{
				ExternalClient:                  base.NewExternalClient(ac, kube, l, r),
				allowLocalKubeconfigCredentials: allowLocalKubeconfigCredentials,
			}
		},
	}

	r := managed.NewReconciler(mgr,
		resource.ManagedKind(v1alpha1.KargoAgentGroupVersionKind),
		base.ReconcilerOptions(o, logger, recorder,
			managed.WithTypedExternalConnector[*v1alpha1.KargoAgent](conn),
			managed.WithInitializers(base.SpecNameAsExternalName(mgr.GetClient(), func(mg *v1alpha1.KargoAgent) string {
				return mg.Spec.ForProvider.Name
			})),
		)...,
	)

	if err := base.AddStateMetrics(mgr, o, &v1alpha1.KargoAgentList{}); err != nil {
		return err
	}

	return ctrl.NewControllerManagedBy(mgr).
		Named(name).
		WithOptions(o.ForControllerRuntime()).
		WithEventFilter(resource.DesiredStateChanged()).
		For(&v1alpha1.KargoAgent{}).
		Complete(ratelimiter.NewReconciler(name, r, o.GlobalRateLimiter))
}

type external struct {
	base.ExternalClient
	allowLocalKubeconfigCredentials bool
}

func (e *external) Observe(ctx context.Context, mg *v1alpha1.KargoAgent) (managed.ExternalObservation, error) { //nolint:gocyclo
	defer base.PropagateObservedGeneration(mg)
	instanceID, err := e.resolveKargoInstanceID(ctx, mg)
	if err != nil {
		return managed.ExternalObservation{}, err
	}
	mg.Spec.ForProvider.KargoInstanceID = instanceID
	// Deletion needs only the Kargo instance and the agent name. Resolving
	// remoteArgocdRef would block it once the referenced Instance is gone.
	if !meta.WasDeleted(mg) {
		if err := e.resolveRemoteArgocd(ctx, mg); err != nil {
			return managed.ExternalObservation{}, err
		}
	}
	terminalFP := mg.Spec.ForProvider
	if terminalFP.Workspace == "" {
		terminalFP.Workspace = e.resolveWorkspaceFromParent(ctx, mg)
	}

	// Short-circuit on a cached terminal write before any gateway
	// round-trip. With the SpecNameAsExternalName initializer the
	// external-name is stamped before the first Create runs, so a bad-
	// input rejection on Create would otherwise loop
	// GetKargoInstanceAgent->NotFound->Create->reject at controller-
	// runtime backoff (~2s). HasTerminalWriteResource is a cheap map
	// lookup so happy-path Observes pay nothing extra.
	if e.HasTerminalWriteResource(mg, v1alpha1.KargoAgentGroupVersionKind) {
		if obs, err, ok := e.suppressTerminalWrite(ctx, mg, terminalFP); ok {
			return obs, err
		}
	}

	if meta.GetExternalName(mg) == "" {
		return managed.ExternalObservation{ResourceExists: false}, nil
	}

	agent, err := e.Client.GetKargoInstanceAgent(ctx, instanceID, meta.GetExternalName(mg))
	if outcome, obs, rerr := base.ClassifyGetError(err); outcome != base.GetOK {
		switch outcome {
		case base.GetOK, base.GetAbsent:
			// GetOK is filtered by the enclosing `if`; GetAbsent's
			// pre-shaped obs (ResourceExists=false) is returned as-is.
		case base.GetProvisioning:
			base.SetHealthCondition(mg, false)
		case base.GetTerminal:
			mg.SetConditions(xpv2.ReconcileError(err))
		}
		return obs, rerr
	}

	actual := apiToSpec(mg.Spec.ForProvider, agent)
	mg.Status.AtProvider = observation.KargoAgent(agent)
	base.SetHealthCondition(mg, mg.Status.AtProvider.HealthStatus.Code == 1)

	// Drift compares against the ExportKargoInstance round-trippable
	// spec, the same wire shape ApplyKargoInstance encodes. Get remains
	// the source of observation fields such as health, reconciliation,
	// and ID. If Export fails or omits the agent, fall back to the
	// Get-derived spec so the reconcile still completes.
	//
	// Always compare spec so a matching desired/observed pair does not
	// trigger Update() on every poll while reconciliation is still
	// pending. Returning ResourceUpToDate=false during provisioning
	// caused a hot-loop of ApplyKargoInstance calls on the Akuity API.
	driftTarget := actual
	statusSpec := actual.KargoAgentSpec
	if exportAgent, found, xerr := e.exportedAgentSpec(ctx, mg, instanceID); xerr != nil {
		mg.SetConditions(xpv2.ReconcileError(xerr))
		return managed.ExternalObservation{}, xerr
	} else if found {
		driftTarget = exportAgent
		statusSpec = exportAgent.KargoAgentSpec
	}
	// Mirror the exported agent sub-tree onto AtProvider when
	// available so compositions and dashboards see the same wire shape
	// that ApplyKargoInstance round-trips. Get remains the fallback
	// while Export is unavailable or the agent is absent during
	// provisioning.
	mg.Status.AtProvider.KargoAgentSpec = statusSpec
	spec := driftSpec()
	desired := mg.Spec.ForProvider
	upToDate, err := base.EvaluateDrift(ctx, spec, &desired, &driftTarget, e.Logger, "KargoAgent")
	if err != nil {
		return managed.ExternalObservation{}, err
	}

	if !upToDate {
		if obs, err, ok := e.suppressTerminalWrite(ctx, mg, terminalFP); ok {
			return obs, err
		}
	} else {
		e.clearTerminalWrite(ctx, mg, terminalFP)
	}

	return managed.ExternalObservation{
		ResourceExists:   true,
		ResourceUpToDate: upToDate,
	}, nil
}

// apply routes Update through ApplyKargoInstance with only the Agents
// slice populated; Create calls it directly so it can roll back a
// failure. The backend narrow-merges into the parent KargoInstance:
// sibling fields (Kargo envelope, Projects, Warehouses, Stages,
// RepoCredentials, etc.) are untouched so this MR coexists with a
// KargoInstance MR owning those. Same pattern Cluster uses against
// ApplyInstance (cluster/convert.go BuildApplyInstanceRequest).
func (e *external) apply(ctx context.Context, mg *v1alpha1.KargoAgent) error {
	req, key, err := e.buildApplyRequest(ctx, mg, true)
	if err != nil {
		return err
	}
	if err := e.Client.ApplyKargoInstance(ctx, req); err != nil {
		return e.RecordTerminalWrite(key, reason.ClassifyApplyError(err))
	}
	if err := e.checkFederationStored(ctx, mg); err != nil {
		return e.RecordTerminalWrite(key, err)
	}
	e.ClearTerminalWrite(key)
	return nil
}

// buildApplyRequest resolves the parent Kargo instance, the remote Argo CD
// and the workspace, then builds the ApplyKargoInstance request together with
// its terminal-write key. exists says the agent is already on the platform.
func (e *external) buildApplyRequest(ctx context.Context, mg *v1alpha1.KargoAgent, exists bool) (*kargov1.ApplyKargoInstanceRequest, base.TerminalWriteKey, error) {
	instanceID, err := e.resolveKargoInstanceID(ctx, mg)
	if err != nil {
		return nil, base.TerminalWriteKey{}, err
	}
	mg.Spec.ForProvider.KargoInstanceID = instanceID
	if err := e.resolveRemoteArgocd(ctx, mg); err != nil {
		return nil, base.TerminalWriteKey{}, err
	}
	// ApplyKargoInstance is workspace-scoped at the HTTP gateway
	// (`/orgs/{org}/workspaces/{workspace_id}/kargo/instances/{id}/apply`);
	// an unset WorkspaceId on the request substitutes empty into the
	// URL template and portal-server 404s. When the user didn't pin a
	// workspace on the KargoAgent CR, inherit it from the parent
	// KargoInstance's spec, the same MR reference the controller
	// already used to resolve the instance ID.
	if mg.Spec.ForProvider.Workspace == "" {
		mg.Spec.ForProvider.Workspace = e.resolveWorkspaceFromParent(ctx, mg)
	}
	key, err := e.kargoAgentTerminalWriteKey(ctx, mg, mg.Spec.ForProvider)
	if err != nil {
		return nil, base.TerminalWriteKey{}, err
	}
	params := mg.Spec.ForProvider
	if exists && params.Namespace == "" {
		// The platform reads an empty namespace as the default one and moves
		// the agent there. A write that also enables federation makes that
		// permanent, so send the namespace the agent has.
		agent, err := e.Client.GetKargoInstanceAgent(ctx, instanceID, meta.GetExternalName(mg))
		if err != nil {
			return nil, base.TerminalWriteKey{}, err
		}
		params.Namespace = agent.GetData().GetNamespace()
	}
	req, err := BuildApplyKargoInstanceRequest(instanceID, params)
	if err != nil {
		return nil, base.TerminalWriteKey{}, e.RecordTerminalWrite(key, reason.ClassifyApplyError(err))
	}
	return req, key, nil
}

func (e *external) Create(ctx context.Context, mg *v1alpha1.KargoAgent) (managed.ExternalCreation, error) {
	defer base.PropagateObservedGeneration(mg)
	req, key, err := e.buildApplyRequest(ctx, mg, false)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	rollback, err := e.createRollback(ctx, mg)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	if err := e.Client.ApplyKargoInstance(ctx, req); err != nil {
		// ApplyKargoInstance can stamp the agent row and still return an
		// error (seen as Internal while the parent Kargo instance is
		// provisioning). The next Observe would then find the agent and
		// never re-run Create, so the manifests below would never be
		// installed. Roll the row back so the retried Create starts
		// clean; nothing is installed yet, hence no kubeconfig target.
		rollback(kube.TargetKubeConfig{}, "apply")
		return managed.ExternalCreation{}, e.RecordTerminalWrite(key, reason.ClassifyApplyError(err))
	}
	if err := e.checkFederationStored(ctx, mg); err != nil {
		rollback(kube.TargetKubeConfig{}, "check-federation")
		return managed.ExternalCreation{}, e.RecordTerminalWrite(key, err)
	}
	e.ClearTerminalWrite(key)

	// ApplyKargoInstance has now stamped the agent row on the parent
	// KargoInstance. Any failure between here and SetExternalName must
	// roll that row back so a retried Create starts clean and a
	// user-initiated kubectl delete (which short-circuits when the
	// external-name annotation is empty) cannot orphan the platform
	// row. Mirrors the cluster-side rollback pattern.
	//
	// One-time apply: when a kubeconfig source is configured, install
	// the agent manifests on the managed cluster before setting the
	// external-name. Server-pushed agent upgrades require a spec change
	// or recreate to re-land on the managed cluster.
	if target := targetKubeConfig(mg.Spec.ForProvider); target.HasKubeConfig() {
		if err := e.installAgentManifests(ctx, mg, target, false); err != nil {
			rollback(target, "install-manifests")
			// Classify install failure as terminal so the next Observe
			// short-circuits via the suppress site instead of
			// hot-looping ApplyKargoInstance + rollback every poll. The
			// terminal-write key is keyed off ForProvider; a spec edit
			// (the only way to fix a bad kubeconfig source) rotates the
			// key and lets Create run again.
			key, kerr := e.kargoAgentTerminalWriteKey(ctx, mg, mg.Spec.ForProvider)
			if kerr != nil {
				return managed.ExternalCreation{}, err
			}
			return managed.ExternalCreation{}, e.RecordTerminalWrite(key, reason.ClassifyManifestInstallError(err))
		}
	}

	meta.SetExternalName(mg, mg.Spec.ForProvider.Name)
	return managed.ExternalCreation{}, nil
}

// checkFederationStored fails a write whose federation block the platform
// did not keep. A platform from before agent federation accepts the block
// and drops it: the manifests it serves hold a static token, and the block
// would be applied again on every poll.
func (e *external) checkFederationStored(ctx context.Context, mg *v1alpha1.KargoAgent) error {
	if mg.Spec.ForProvider.KargoAgentSpec.Data.Federation == nil {
		return nil
	}
	agent, err := e.Client.GetKargoInstanceAgent(ctx, mg.Spec.ForProvider.KargoInstanceID, mg.Spec.ForProvider.Name)
	if err != nil {
		return fmt.Errorf("could not check that agent federation was enabled: %w", err)
	}
	if !agent.GetData().GetFederation().GetEnabled() {
		return reason.AsTerminal(base.ErrFederationNotStored)
	}
	return nil
}

// createRollback returns the rollback Create runs when a step fails. Only
// an agent this attempt adds is rolled back: one that already existed
// before the apply is not Create's to delete, so its rollback is a no-op.
func (e *external) createRollback(ctx context.Context, mg *v1alpha1.KargoAgent) (func(target kube.TargetKubeConfig, stage string), error) {
	_, err := e.Client.GetKargoInstanceAgent(ctx, mg.Spec.ForProvider.KargoInstanceID, mg.Spec.ForProvider.Name)
	switch {
	case err == nil:
		return func(_ kube.TargetKubeConfig, stage string) {
			e.Logger.Debug("kargo agent existed before create; skipping rollback",
				"stage", stage,
				"kargoInstanceID", mg.Spec.ForProvider.KargoInstanceID,
				"agentName", mg.Spec.ForProvider.Name,
			)
		}, nil
	case reason.IsNotFound(err):
		return func(target kube.TargetKubeConfig, stage string) {
			e.rollbackCreatedAgent(ctx, mg, target, stage)
		}, nil
	default:
		return nil, fmt.Errorf("could not check whether kargo agent %s exists: %w", mg.Spec.ForProvider.Name, err)
	}
}

// rollbackCreatedAgent removes the agent row from the parent
// KargoInstance (and optionally strips partially-installed manifests)
// when a Create-path step fails after ApplyKargoInstance landed. Errors
// during rollback are logged at info level rather than returned: the
// caller's original failure is the user-visible error and a rollback
// failure must not mask it.
func (e *external) rollbackCreatedAgent(ctx context.Context, mg *v1alpha1.KargoAgent, target kube.TargetKubeConfig, stage string) {
	if mg.Spec.ForProvider.RemoveAgentResourcesOnDestroy && target.HasKubeConfig() {
		if err := e.installAgentManifests(ctx, mg, target, true); err != nil {
			e.Logger.Info("rollback could not strip partially-installed kargo agent manifests",
				"stage", stage,
				"error", err,
				"kargoInstanceID", mg.Spec.ForProvider.KargoInstanceID,
				"agentName", mg.Spec.ForProvider.Name,
			)
		}
	}
	if err := e.Client.DeleteKargoInstanceAgent(ctx, mg.Spec.ForProvider.KargoInstanceID, mg.Spec.ForProvider.Name); err != nil {
		e.Logger.Info("rollback after create failure left platform row stamped",
			"stage", stage,
			"error", err,
			"kargoInstanceID", mg.Spec.ForProvider.KargoInstanceID,
			"agentName", mg.Spec.ForProvider.Name,
		)
	}
}

func (e *external) Update(ctx context.Context, mg *v1alpha1.KargoAgent) (managed.ExternalUpdate, error) {
	defer base.PropagateObservedGeneration(mg)
	return managed.ExternalUpdate{}, e.apply(ctx, mg)
}

func (e *external) Delete(ctx context.Context, mg *v1alpha1.KargoAgent) (managed.ExternalDelete, error) {
	defer base.PropagateObservedGeneration(mg)
	e.ClearTerminalWriteResource(mg, v1alpha1.KargoAgentGroupVersionKind)

	name := meta.GetExternalName(mg)
	if name == "" {
		return managed.ExternalDelete{}, nil
	}
	instanceID, err := e.resolveKargoInstanceID(ctx, mg)
	if err != nil {
		return managed.ExternalDelete{}, err
	}

	// Remove agent resources from the managed cluster before issuing
	// the platform-side delete, so the managed cluster's kube-apiserver
	// no longer has agent workloads pointing at a soon-to-be-gone
	// platform row. Mirrors Cluster.Delete with
	// removeAgentResourcesOnDestroy=true.
	if mg.Spec.ForProvider.RemoveAgentResourcesOnDestroy {
		if target := targetKubeConfig(mg.Spec.ForProvider); target.HasKubeConfig() {
			if err := e.installAgentManifests(ctx, mg, target, true); err != nil {
				return managed.ExternalDelete{}, err
			}
		}
	}

	if err := e.Client.DeleteKargoInstanceAgent(ctx, instanceID, name); err != nil {
		// The Akuity API rejects agent deletion while the agent is
		// still connected to a managed cluster; surface the error as
		// reason.Retryable so controller-runtime requeues with
		// backoff instead of failing the reconcile terminally.
		if isConnectedAgentDeleteError(err) {
			return managed.ExternalDelete{}, reason.AsRetryable(err)
		}
		return managed.ExternalDelete{}, err
	}
	return managed.ExternalDelete{}, nil
}

// targetKubeConfig projects the forProvider kubeconfig fields into the
// shared TargetKubeConfig struct.
func targetKubeConfig(fp v1alpha1.KargoAgentParameters) kube.TargetKubeConfig {
	return kube.TargetKubeConfig{
		EnableInCluster: fp.EnableInClusterKubeConfig,
		SecretName:      fp.KubeConfigSecretRef.Name,
		SecretNamespace: fp.KubeConfigSecretRef.Namespace,
	}
}

// installAgentManifests fetches the Akuity-generated install manifests
// for mg's agent and applies (or deletes when del is true) them onto
// the cluster identified by target. Requires mg.Spec.ForProvider
// .KargoInstanceID to be resolved.
//
// Uses the wait-for-reconciliation manifest fetcher so the first Create
// right after ApplyKargoInstance doesn't race the gateway's manifest
// renderer and hit codes.Unavailable.
// A one-shot failure here would leave the platform row stamped without
// the agent installed on the managed cluster because
// Update does not retry manifest installation.
func (e *external) installAgentManifests(ctx context.Context, mg *v1alpha1.KargoAgent, target kube.TargetKubeConfig, del bool) error {
	instanceID := mg.Spec.ForProvider.KargoInstanceID
	manifests, err := e.Client.GetKargoInstanceAgentManifests(ctx, instanceID, mg.Spec.ForProvider.Name)
	if err != nil {
		return fmt.Errorf("could not get kargo agent manifests to %s: %w", applyVerb(del), err)
	}
	target.AllowLocalCredentials = e.allowLocalKubeconfigCredentials
	if err := kube.ApplyManifestsToTarget(ctx, e.Kube, e.Logger, target, manifests, del); err != nil {
		return fmt.Errorf("could not %s kargo agent manifests: %w", applyVerb(del), err)
	}
	return nil
}

func applyVerb(del bool) string {
	if del {
		return "delete"
	}
	return "apply"
}

func (e *external) Disconnect(_ context.Context) error { return nil }

func (e *external) suppressTerminalWrite(ctx context.Context, mg *v1alpha1.KargoAgent, fp v1alpha1.KargoAgentParameters) (managed.ExternalObservation, error, bool) {
	if e.TerminalWrites == nil {
		return managed.ExternalObservation{}, nil, false
	}
	key, err := e.kargoAgentTerminalWriteKey(ctx, mg, fp)
	if err != nil {
		return e.SkipTerminalWriteGuard(err)
	}
	return e.SuppressTerminalWrite(mg, key)
}

func (e *external) kargoAgentTerminalWriteKey(ctx context.Context, mg *v1alpha1.KargoAgent, fp v1alpha1.KargoAgentParameters) (base.TerminalWriteKey, error) {
	req, err := BuildApplyKargoInstanceRequest(fp.KargoInstanceID, fp)
	targetFP := kube.TargetFingerprint(ctx, e.Kube, targetKubeConfig(fp))
	if err != nil {
		return base.NewTerminalWriteKey(mg, v1alpha1.KargoAgentGroupVersionKind, "build-error", fp, targetFP, err.Error())
	}
	return base.NewTerminalWriteKey(mg, v1alpha1.KargoAgentGroupVersionKind, req, targetFP)
}

func (e *external) clearTerminalWrite(ctx context.Context, mg *v1alpha1.KargoAgent, fp v1alpha1.KargoAgentParameters) {
	if !e.HasTerminalWriteResource(mg, v1alpha1.KargoAgentGroupVersionKind) {
		return
	}
	key, err := e.kargoAgentTerminalWriteKey(ctx, mg, fp)
	if err != nil {
		e.LogTerminalWriteGuardSkipped(err)
		return
	}
	e.ClearTerminalWrite(key)
}

// exportedAgentSpec returns the canonical KargoAgentParameters for
// mg.Spec.ForProvider.Name built from ExportKargoInstance's response.
// `found` is false when Export succeeds but the agent is absent from
// the Agents slice (e.g. server lag mid-provisioning); caller falls
// back to Get-based drift in that case. Transport failures are logged
// and treated as not found so observation can fall back to Get; errors
// are decode/schema failures in the Export payload.
func (e *external) exportedAgentSpec(ctx context.Context, mg *v1alpha1.KargoAgent, instanceID string) (v1alpha1.KargoAgentParameters, bool, error) {
	// ExportKargoInstance is workspace-scoped at the HTTP gateway; an
	// empty workspace 404s on multi-workspace orgs. Resolve the same
	// way apply() does: prefer the spec value, fall back to the parent
	// KargoInstance's workspace. Keeps Export on the happy path so the
	// GetKargoInstanceAgent fallback only triggers on real Export
	// failures rather than a deterministic 404.
	workspace := mg.Spec.ForProvider.Workspace
	if workspace == "" {
		workspace = e.resolveWorkspaceFromParent(ctx, mg)
	}
	exp, err := e.Client.ExportKargoInstance(ctx, instanceID, workspace)
	if err != nil {
		e.Logger.Debug("ExportKargoInstance failed; falling back to GetKargoInstanceAgent for drift", "err", err)
		return v1alpha1.KargoAgentParameters{}, false, nil
	}
	agentName := mg.Spec.ForProvider.Name
	for _, entry := range exp.GetAgents() {
		if entry == nil {
			continue
		}
		wire := &akuitytypes.KargoAgent{}
		raw, merr := entry.MarshalJSON()
		if merr != nil {
			return v1alpha1.KargoAgentParameters{}, false, fmt.Errorf("encode exported agent: %w", merr)
		}
		if uerr := json.Unmarshal(raw, wire); uerr != nil {
			return v1alpha1.KargoAgentParameters{}, false, fmt.Errorf("decode exported agent: %w", uerr)
		}
		if wire.GetName() != agentName {
			continue
		}
		return wireToSpec(mg.Spec.ForProvider, wire), true, nil
	}
	return v1alpha1.KargoAgentParameters{}, false, nil
}

// resolveWorkspaceFromParent returns the workspace of the parent
// KargoInstance pointed at by mg.Spec.ForProvider.KargoInstanceRef, or
// "" when there is no ref or the lookup fails. Used by apply() and
// exportedAgentSpec() when the user did not pin a workspace on the
// KargoAgent CR. Mirrors
// the workspace resolution used by apply().
func (e *external) resolveWorkspaceFromParent(ctx context.Context, mg *v1alpha1.KargoAgent) string {
	ref := mg.Spec.ForProvider.KargoInstanceRef
	if ref == nil || ref.Name == "" {
		return ""
	}
	parent := &v1alpha1.KargoInstance{}
	key := k8stypes.NamespacedName{Name: ref.Name, Namespace: mg.GetNamespace()}
	if err := e.Kube.Get(ctx, key, parent); err != nil {
		return ""
	}
	if parent.Spec.ForProvider.Workspace != "" {
		return parent.Spec.ForProvider.Workspace
	}
	return parent.Status.AtProvider.Workspace
}

// resolveKargoInstanceID returns the Akuity ID of the owning Kargo
// instance (either the explicit ID or via same-namespace KargoInstanceRef).
func (e *external) resolveKargoInstanceID(ctx context.Context, mg *v1alpha1.KargoAgent) (string, error) {
	if mg.Spec.ForProvider.KargoInstanceID != "" {
		return mg.Spec.ForProvider.KargoInstanceID, nil
	}
	if mg.Spec.ForProvider.KargoInstanceRef == nil || mg.Spec.ForProvider.KargoInstanceRef.Name == "" {
		return "", fmt.Errorf("one of spec.forProvider.kargoInstanceId or spec.forProvider.kargoInstanceRef must be set")
	}

	ki := &v1alpha1.KargoInstance{}
	key := k8stypes.NamespacedName{Name: mg.Spec.ForProvider.KargoInstanceRef.Name, Namespace: mg.GetNamespace()}
	if err := e.Kube.Get(ctx, key, ki); err != nil {
		return "", fmt.Errorf("could not resolve KargoInstanceRef %s/%s: %w", key.Namespace, key.Name, err)
	}
	if ki.Status.AtProvider.ID != "" {
		return ki.Status.AtProvider.ID, nil
	}
	// Bootstrapping fallback: resolve by name via the Akuity API.
	remote, err := e.Client.GetKargoInstance(ctx, ki.Spec.ForProvider.Name)
	if err != nil {
		return "", fmt.Errorf("could not resolve KargoInstance %q on Akuity API: %w", ki.Spec.ForProvider.Name, err)
	}
	return remote.GetId(), nil
}

// resolveRemoteArgocd fills kargoAgentSpec.data.remoteArgocd with the
// Akuity ID of the Instance referenced by RemoteArgocdRef. An explicit
// remoteArgocd is left untouched, the same precedence KargoInstanceID
// has over KargoInstanceRef.
func (e *external) resolveRemoteArgocd(ctx context.Context, mg *v1alpha1.KargoAgent) error {
	data := &mg.Spec.ForProvider.KargoAgentSpec.Data
	ref := mg.Spec.ForProvider.RemoteArgocdRef
	if data.RemoteArgocd != "" || ref == nil || ref.Name == "" {
		return nil
	}

	instance := &v1alpha1.Instance{}
	key := k8stypes.NamespacedName{Name: ref.Name, Namespace: mg.GetNamespace()}
	if err := e.Kube.Get(ctx, key, instance); err != nil {
		return fmt.Errorf("could not resolve RemoteArgocdRef %s/%s: %w", key.Namespace, key.Name, err)
	}
	if instance.Status.AtProvider.ID != "" {
		data.RemoteArgocd = instance.Status.AtProvider.ID
		return nil
	}
	// Bootstrapping fallback: resolve by name via the Akuity API.
	remote, err := e.Client.GetInstance(ctx, instance.Spec.ForProvider.Name)
	if err != nil {
		return fmt.Errorf("could not resolve Instance %q on Akuity API: %w", instance.Spec.ForProvider.Name, err)
	}
	if remote.GetId() == "" {
		return fmt.Errorf("instance %q has no Akuity ID yet", instance.Spec.ForProvider.Name)
	}
	data.RemoteArgocd = remote.GetId()
	return nil
}

// isConnectedAgentDeleteError recognises the Akuity API error surface
// that indicates a KargoAgent cannot be deleted because a managed
// cluster is still connected to it. The exact message is API-driven
// and subject to wording drift; match loosely on the stable
// substring.
func isConnectedAgentDeleteError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connected") && strings.Contains(msg, "agent")
}
