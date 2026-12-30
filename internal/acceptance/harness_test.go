//go:build acc

// Package acceptance_test runs the provider's controllers in this process
// against a real Akuity Platform.
package acceptance_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/feature"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/ratelimiter"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/go-logr/logr/testr"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/apimachinery/pkg/util/wait"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/akuity/api-client-go/pkg/api/gateway/accesscontrol"
	gwoption "github.com/akuity/api-client-go/pkg/api/gateway/option"
	orgcv1 "github.com/akuity/api-client-go/pkg/api/gen/organization/v1"
	idv1 "github.com/akuity/api-client-go/pkg/api/gen/types/id/v1"
	httpctx "github.com/akuity/grpc-gateway-client/pkg/http/context"
	"github.com/akuityio/provider-crossplane-akuity/apis"
	corev1alpha1 "github.com/akuityio/provider-crossplane-akuity/apis/core/v1alpha1"
	apisv1alpha1 "github.com/akuityio/provider-crossplane-akuity/apis/v1alpha1"
	akuityclient "github.com/akuityio/provider-crossplane-akuity/internal/clients/akuity"
	akuity "github.com/akuityio/provider-crossplane-akuity/internal/controller"
	"github.com/akuityio/provider-crossplane-akuity/internal/controller/config"
	crossplanetypes "github.com/akuityio/provider-crossplane-akuity/internal/types/generated/crossplane/v1alpha1"
)

const (
	providerConfigName = "default"
	pollInterval       = 2 * time.Second
	quietReconciles    = 2
	// settleTimeout bounds one step: the reconcile plus the platform's own processing.
	// Provisioning several instances at once is what takes minutes.
	settleTimeout = 10 * time.Minute
)

// harness is the running provider plus clients for the checks.
type harness struct {
	root     *testing.T
	kube     client.Client
	platform akuityclient.Client
	// sent counts update events per managed resource UID.
	sent       *sync.Map
	reconciles *sync.Map
	metrics    prometheus.Gatherer

	instanceOnce sync.Once
	instanceID   string

	kargoInstanceOnce sync.Once
	kargoInstanceID   string
}

func requireEnv(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	require.NotEmpty(t, v, "%s must be set", name)
	return v
}

// start brings up an API server, the provider's controllers and a ProviderConfig
// for the platform named by the AKUITY_* variables.
func start(t *testing.T) *harness {
	t.Helper()
	var (
		serverURL = requireEnv(t, "AKUITY_SERVER_URL")
		orgName   = requireEnv(t, "AKUITY_ORG_NAME")
		keyID     = requireEnv(t, "AKUITY_API_KEY_ID")
		keySecret = requireEnv(t, "AKUITY_API_KEY_SECRET")
		skipTLS   = os.Getenv("AKUITY_SKIP_TLS_VERIFY") == "true"
	)
	require.True(t, strings.EqualFold(os.Getenv("AKUITY_PROVIDER_ENABLE_VALIDATION_METRICS"), "true"),
		"set AKUITY_PROVIDER_ENABLE_VALIDATION_METRICS=true before starting the test process (make test-acc does this)")
	ctx, cancel := context.WithCancel(context.Background())

	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "package", "crds")},
		ErrorIfCRDPathMissing: true,
	}
	restCfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { _ = env.Stop() })

	s := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(s))
	require.NoError(t, apis.AddToScheme(s))

	log := testr.New(t)
	ctrl.SetLogger(log)
	mgr, err := ctrl.NewManager(restCfg, ctrl.Options{Scheme: s, Metrics: metricsserver.Options{BindAddress: "0"}})
	require.NoError(t, err)
	sent := &sync.Map{}
	reconciles := &sync.Map{}
	require.NoError(t, akuity.Setup(countingManager{Manager: mgr, sent: sent, reconciles: reconciles}, controller.Options{
		Logger:                  logging.NewLogrLogger(log),
		MaxConcurrentReconciles: 4,
		PollInterval:            pollInterval,
		GlobalRateLimiter:       ratelimiter.NewGlobal(100),
		Features:                &feature.Flags{},
	}))
	errCh := make(chan error, 1)
	go func() { errCh <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-errCh)
	})

	kube, err := client.New(restCfg, client.Options{Scheme: s})
	require.NoError(t, err)
	setupCtx, setupCancel := context.WithTimeout(ctx, settleTimeout)
	defer setupCancel()

	cred := accesscontrol.NewAPIKeyCredential(keyID, keySecret)
	org, err := orgcv1.NewOrganizationServiceGatewayClient(gwoption.NewClient(serverURL, skipTLS)).GetOrganization(
		httpctx.SetAuthorizationHeader(setupCtx, cred.Scheme(), cred.Credential()),
		&orgcv1.GetOrganizationRequest{Id: orgName, IdType: idv1.Type_NAME},
	)
	require.NoError(t, err)

	credentials, err := json.Marshal(map[string]string{
		config.CredentialsAPIKeyID:     keyID,
		config.CredentialsAPIKeySecret: keySecret,
	})
	require.NoError(t, err)
	require.NoError(t, kube.Create(setupCtx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "akuity-credentials", Namespace: "default"},
		Data:       map[string][]byte{"credentials": credentials},
	}))
	require.NoError(t, kube.Create(setupCtx, &apisv1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{Name: providerConfigName},
		Spec: apisv1alpha1.ProviderConfigSpec{
			CredentialsSecretRef: xpv2.SecretKeySelector{
				SecretReference: xpv2.SecretReference{Name: "akuity-credentials", Namespace: "default"},
				Key:             "credentials",
			},
			OrganizationID: org.GetOrganization().GetId(),
			ServerURL:      serverURL,
			SkipTLSVerify:  skipTLS,
		},
	}))

	platform, err := config.GetAkuityClientFromProviderConfig(setupCtx, kube, providerConfigName)
	require.NoError(t, err)
	return &harness{root: t, kube: kube, platform: platform, sent: sent, reconciles: reconciles, metrics: ctrlmetrics.Registry}
}

func randomName(prefix string) string {
	return fmt.Sprintf("%s-%s", prefix, rand.String(8))
}

func providerConfigRef() *xpv2.Reference {
	return &xpv2.Reference{Name: providerConfigName}
}

// createShared creates mg through the provider, deletes it when the root test ends
// and returns its ID once the provider has recorded one.
func (h *harness) createShared(ctx context.Context, t *testing.T, mg resource.Managed, id func() string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()
	require.NoError(t, h.kube.Create(ctx, mg))
	h.root.Cleanup(func() { h.deleteAndWait(context.WithoutCancel(ctx), h.root, mg) })
	h.waitSynced(ctx, t, mg)
	require.NoError(t, eventually(ctx, func(ctx context.Context, c require.TestingT) {
		require.NoError(c, h.kube.Get(ctx, client.ObjectKeyFromObject(mg), mg))
		assert.NotEmpty(c, id())
	}), "%T %s has no ID: %s", mg, mg.GetName(), conditions(mg))
	return id()
}

// sharedInstance returns the ID of an Argo CD instance that all cases use.
// InstanceIpAllowList writes one field of it, so only one case may create that kind on it.
func (h *harness) sharedInstance(ctx context.Context, t *testing.T) string {
	t.Helper()
	h.instanceOnce.Do(func() {
		inst := newInstance(t, randomName("xp-acc"))
		h.instanceID = h.createShared(ctx, t, inst, func() string { return inst.Status.AtProvider.ID })
	})
	require.NotEmpty(t, h.instanceID, "the shared Argo CD instance was not created")
	return h.instanceID
}

// sharedKargoInstance returns the ID of a Kargo instance that all cases use.
// KargoDefaultShardAgent writes one field of it, so only one case may create that kind on it.
func (h *harness) sharedKargoInstance(ctx context.Context, t *testing.T) string {
	t.Helper()
	h.kargoInstanceOnce.Do(func() {
		inst := newKargoInstance(t, randomName("xp-acc"))
		h.kargoInstanceID = h.createShared(ctx, t, inst, func() string { return inst.Status.AtProvider.ID })
	})
	require.NotEmpty(t, h.kargoInstanceID, "the shared Kargo instance was not created")
	return h.kargoInstanceID
}

func newInstance(t *testing.T, name string) *corev1alpha1.Instance {
	t.Helper()
	return &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1alpha1.InstanceSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{ProviderConfigReference: providerConfigRef()},
			ForProvider: corev1alpha1.InstanceParameters{
				Name: name,
				ArgoCD: &crossplanetypes.ArgoCD{
					Spec: crossplanetypes.ArgoCDSpec{Version: requireEnv(t, "AKUITY_ARGOCD_INSTANCE_VERSION")},
				},
			},
		},
	}
}

func newKargoInstance(t *testing.T, name string) *corev1alpha1.KargoInstance {
	t.Helper()
	return &corev1alpha1.KargoInstance{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1alpha1.KargoInstanceSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{ProviderConfigReference: providerConfigRef()},
			ForProvider: corev1alpha1.KargoInstanceParameters{
				Name:  name,
				Kargo: crossplanetypes.KargoSpec{Version: requireEnv(t, "AKUITY_KARGO_VERSION")},
			},
		},
	}
}

// waitSynced waits until the provider reports Synced=True for mg's current generation.
func (h *harness) waitSynced(ctx context.Context, t *testing.T, mg resource.Managed) {
	t.Helper()
	require.NoError(t, eventually(ctx, func(ctx context.Context, c require.TestingT) {
		require.NoError(c, h.kube.Get(ctx, client.ObjectKeyFromObject(mg), mg))
		last := mg.GetCondition(xpv2.TypeSynced)
		assert.Equal(c, corev1.ConditionTrue, last.Status)
		assert.Equal(c, mg.GetGeneration(), last.ObservedGeneration)
	}), "%T %s is not synced: %s", mg, mg.GetName(), conditions(mg))
}

// countingManager hands out event recorders that count update events in this process.
// Events read back from the API server cannot be counted: the recorder drops them past a rate limit.
type countingManager struct {
	ctrl.Manager

	sent       *sync.Map
	reconciles *sync.Map
}

func (m countingManager) GetClient() client.Client {
	return countingClient{Client: m.Manager.GetClient(), reconciles: m.reconciles}
}

func (m countingManager) GetEventRecorderFor(name string) record.EventRecorder {
	return countingRecorder{m.Manager.GetEventRecorderFor(name), m.sent} //nolint:staticcheck
}

type countingRecorder struct {
	record.EventRecorder

	sent *sync.Map
}

func (r countingRecorder) AnnotatedEventf(obj runtime.Object, annotations map[string]string, eventtype, reason, messageFmt string, args ...any) {
	if mg, ok := obj.(resource.Managed); ok && (reason == "UpdatedExternalResource" || reason == "CannotUpdateExternalResource") {
		n, _ := r.sent.LoadOrStore(mg.GetUID(), new(atomic.Int32))
		n.(*atomic.Int32).Add(1)
	}
	r.EventRecorder.AnnotatedEventf(obj, annotations, eventtype, reason, messageFmt, args...)
}

// updates counts the update requests the provider has sent for mg, failed ones included.
func (h *harness) updates(mg resource.Managed) int32 {
	n, ok := h.sent.Load(mg.GetUID())
	if !ok {
		return 0
	}
	return n.(*atomic.Int32).Load()
}

type countingClient struct {
	client.Client
	reconciles *sync.Map
}

func (c countingClient) Status() client.SubResourceWriter {
	return countingStatusWriter{SubResourceWriter: c.Client.Status(), reconciles: c.reconciles}
}

type countingStatusWriter struct {
	client.SubResourceWriter
	reconciles *sync.Map
}

func (w countingStatusWriter) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	if err := w.SubResourceWriter.Update(ctx, obj, opts...); err != nil {
		return err
	}
	if mg, ok := obj.(resource.Managed); ok {
		synced := mg.GetCondition(xpv2.TypeSynced)
		// Healthy no-op reconciles still write status, even when it is unchanged.
		if synced.Status == corev1.ConditionTrue && synced.ObservedGeneration == mg.GetGeneration() {
			n, _ := w.reconciles.LoadOrStore(mg.GetUID(), new(atomic.Int32))
			n.(*atomic.Int32).Add(1)
		}
	}
	return nil
}

func (h *harness) completedReconciles(mg resource.Managed) int32 {
	n, ok := h.reconciles.Load(mg.GetUID())
	if !ok {
		return 0
	}
	return n.(*atomic.Int32).Load()
}

func (h *harness) requireQuiet(ctx context.Context, t *testing.T, mg resource.Managed) {
	t.Helper()
	require.NoError(t, h.waitQuiet(ctx, mg), "%T %s did not stay quiet", mg, mg.GetName())
}

func (h *harness) waitQuiet(ctx context.Context, mg resource.Managed) error {
	ctx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()

	before, err := h.platformInstance(ctx, mg)
	if err != nil {
		return err
	}
	writes, err := h.apiWrites(before)
	if err != nil {
		return err
	}
	generation := mg.GetGeneration()
	updates := h.updates(mg)
	reconciles := h.completedReconciles(mg)
	return wait.PollUntilContextCancel(ctx, pollInterval, true, func(ctx context.Context) (bool, error) {
		completed := h.completedReconciles(mg)
		if err := h.kube.Get(ctx, client.ObjectKeyFromObject(mg), mg); err != nil {
			return false, err
		}
		if mg.GetGeneration() != generation {
			return false, fmt.Errorf("Kubernetes generation changed from %d to %d", generation, mg.GetGeneration())
		}
		if h.updates(mg) != updates {
			return false, fmt.Errorf("the provider sent another update after the resource settled")
		}
		synced := mg.GetCondition(xpv2.TypeSynced)
		if synced.Status != corev1.ConditionTrue || synced.ObservedGeneration != generation {
			return false, fmt.Errorf("resource is no longer synced: %s", conditions(mg))
		}
		if completed-reconciles < quietReconciles {
			return false, nil
		}
		after, err := h.platformInstance(ctx, mg)
		if err != nil {
			return false, err
		}
		if after.GetId() != before.GetId() || after.GetGeneration() != before.GetGeneration() {
			return false, fmt.Errorf("AKP instance %s generation changed from %d to %d", before.GetId(), before.GetGeneration(), after.GetGeneration())
		}
		afterWrites, err := h.apiWrites(after)
		if err != nil {
			return false, err
		}
		if afterWrites != writes {
			return false, fmt.Errorf("AKP instance %s received %g additional API writes", before.GetId(), afterWrites-writes)
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return true, nil
	})
}

type platformInstance interface {
	GetId() string
	GetName() string
	GetGeneration() uint32
}

// Child resources write through their parent instance, which owns the API write counters.
func (h *harness) platformInstance(ctx context.Context, mg resource.Managed) (platformInstance, error) {
	switch mg := mg.(type) {
	case *corev1alpha1.Instance:
		return h.platform.GetInstance(ctx, mg.Spec.ForProvider.Name)
	case *corev1alpha1.Cluster:
		return h.platform.GetInstanceByID(ctx, mg.Spec.ForProvider.InstanceID)
	case *corev1alpha1.InstanceIpAllowList:
		return h.platform.GetInstanceByID(ctx, mg.Spec.ForProvider.InstanceID)
	case *corev1alpha1.KargoInstance:
		return h.platform.GetKargoInstance(ctx, mg.Spec.ForProvider.Name)
	case *corev1alpha1.KargoAgent:
		return h.platform.GetKargoInstanceByID(ctx, mg.Spec.ForProvider.KargoInstanceID)
	case *corev1alpha1.KargoDefaultShardAgent:
		return h.platform.GetKargoInstanceByID(ctx, mg.Spec.ForProvider.KargoInstanceID)
	default:
		return nil, fmt.Errorf("unsupported managed resource %T", mg)
	}
}

func (h *harness) apiWrites(instance platformInstance) (float64, error) {
	families, err := h.metrics.Gather()
	if err != nil {
		return 0, err
	}
	var total float64
	found := false
	for _, family := range families {
		if family.GetName() != "akuity_api_client_writes_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() != "resource_id" {
					continue
				}
				for _, id := range []string{instance.GetId(), instance.GetName()} {
					if id != "" && (label.GetValue() == id || strings.HasPrefix(label.GetValue(), id+"/")) {
						total += metric.GetCounter().GetValue()
						found = true
						break
					}
				}
			}
		}
	}
	if !found {
		return 0, fmt.Errorf("no API write metrics for AKP instance %s; enable AKUITY_PROVIDER_ENABLE_VALIDATION_METRICS before startup", instance.GetId())
	}
	return total, nil
}

// create creates mg and deletes it when t ends.
func (h *harness) create(ctx context.Context, t *testing.T, mg resource.Managed) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()
	require.NoError(t, h.kube.Create(ctx, mg))
	t.Cleanup(func() { h.deleteAndWait(context.WithoutCancel(ctx), t, mg) })
}

// settle waits until the provider has applied mg's current spec and check passes,
// then requires the provider to stay quiet. check sees a fresh read of mg.
func (h *harness) settle(ctx context.Context, t *testing.T, mg resource.Managed, check func(context.Context, require.TestingT)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()
	h.waitSynced(ctx, t, mg)
	require.NoError(t, eventually(ctx, func(ctx context.Context, c require.TestingT) {
		require.NoError(c, h.kube.Get(ctx, client.ObjectKeyFromObject(mg), mg))
		check(ctx, c)
	}), "%T %s: %s", mg, mg.GetName(), conditions(mg))
	h.requireQuiet(ctx, t, mg)
}

// update changes mg's spec with mutate and requires the provider to send an update for it.
func (h *harness) update(ctx context.Context, t *testing.T, mg resource.Managed, mutate func(), check func(context.Context, require.TestingT)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()
	sent := h.updates(mg)
	require.NoError(t, retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := h.kube.Get(ctx, client.ObjectKeyFromObject(mg), mg); err != nil {
			return err
		}
		mutate()
		return h.kube.Update(ctx, mg)
	}))
	h.settle(ctx, t, mg, check)
	require.Greater(t, h.updates(mg), sent, "the spec change sent no update")
}

// deleteAndWait deletes mg and waits until the provider has released it.
func (h *harness) deleteAndWait(ctx context.Context, t *testing.T, mg resource.Managed) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()
	require.NoError(t, client.IgnoreNotFound(h.kube.Delete(ctx, mg)))
	require.NoError(t, eventually(ctx, func(ctx context.Context, c require.TestingT) {
		assert.True(c, apierrors.IsNotFound(h.kube.Get(ctx, client.ObjectKeyFromObject(mg), mg)))
	}), "%T %s was not deleted: %s", mg, mg.GetName(), conditions(mg))
}

// attempt collects the failures of one run of a check.
type attempt struct{ failures []string }

func (a *attempt) Errorf(format string, args ...any) {
	a.failures = append(a.failures, fmt.Sprintf(format, args...))
}

func (a *attempt) FailNow() { goruntime.Goexit() }

// eventually runs check every pollInterval until it passes or the step deadline expires.
// A run of check always ends before the next one starts and before eventually returns:
// the checks write to objects that the caller reads afterwards.
func eventually(ctx context.Context, check func(context.Context, require.TestingT)) error {
	ctx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()
	var last *attempt
	err := wait.PollUntilContextCancel(ctx, pollInterval, true, func(ctx context.Context) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		last = &attempt{}
		done := make(chan struct{})
		go func() { // FailNow ends the goroutine it is called from.
			defer close(done)
			check(ctx, last)
		}()
		<-done
		return len(last.failures) == 0, ctx.Err()
	})
	if err != nil && last != nil && len(last.failures) != 0 {
		return fmt.Errorf("%w: %s", err, strings.Join(last.failures, "\n"))
	}
	return err
}

// conditions formats mg's conditions for a failure message, at the time the message is printed.
func conditions(mg resource.Managed) fmt.Stringer { return conditionsOf{mg} }

type conditionsOf struct{ mg resource.Managed }

func (c conditionsOf) String() string {
	out := ""
	for _, t := range []xpv2.ConditionType{xpv2.TypeSynced, xpv2.TypeReady} {
		cond := c.mg.GetCondition(t)
		out += fmt.Sprintf("%s=%s (%s) %s; ", t, cond.Status, cond.Reason, cond.Message)
	}
	return out
}
