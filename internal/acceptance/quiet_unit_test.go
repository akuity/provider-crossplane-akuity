//go:build acc

package acceptance_test

import (
	"context"
	"sync"
	"testing"
	"time"

	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	argocdv1 "github.com/akuity/api-client-go/pkg/api/gen/argocd/v1"
	"github.com/akuityio/provider-crossplane-akuity/apis"
	corev1alpha1 "github.com/akuityio/provider-crossplane-akuity/apis/core/v1alpha1"
	akuitymock "github.com/akuityio/provider-crossplane-akuity/internal/clients/akuity/mock"
)

type quietSuite struct{ suite.Suite }

func TestQuiet(t *testing.T) { suite.Run(t, new(quietSuite)) }

func (s *quietSuite) TestReconcilesAndWrites() {
	for _, tc := range []struct {
		name           string
		reconciles     int
		otherResource  bool
		writeTarget    string
		kubeGeneration int64
		akpGeneration  uint32
		wantErr        string
	}{
		{name: "two reconciles without writes", reconciles: 2},
		{name: "stopped controller", wantErr: "deadline"},
		{name: "only one reconcile", reconciles: 1, wantErr: "deadline"},
		{name: "another resource reconciles", reconciles: 2, otherResource: true, wantErr: "deadline"},
		{name: "redundant write without generation change", reconciles: 2, writeTarget: "instance-id", wantErr: "additional API writes"},
		{name: "child write", reconciles: 2, writeTarget: "instance-id/cluster", wantErr: "additional API writes"},
		{name: "unrelated instance writes", reconciles: 2, writeTarget: "other-instance"},
		{name: "Kubernetes generation changes", reconciles: 2, kubeGeneration: 2, wantErr: "Kubernetes generation changed"},
		{name: "AKP generation changes", reconciles: 2, akpGeneration: 8, wantErr: "AKP instance instance-id generation changed"},
	} {
		s.Run(tc.name, func() {
			timeout := 5 * time.Second
			if tc.wantErr == "deadline" {
				timeout = 50 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(s.T().Context(), timeout)
			defer cancel()
			mg := &corev1alpha1.Instance{
				ObjectMeta: metav1.ObjectMeta{Name: "instance", UID: "instance-uid", Generation: 1},
				Spec:       corev1alpha1.InstanceSpec{ForProvider: corev1alpha1.InstanceParameters{Name: "instance"}},
			}
			synced := xpv2.ReconcileSuccess()
			synced.ObservedGeneration = 1
			mg.SetConditions(synced)
			other := mg.DeepCopy()
			other.Name, other.UID = "other", "other-uid"
			metrics := prometheus.NewRegistry()
			writes := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "akuity_api_client_writes_total"}, []string{"method", "resource_id"})
			metrics.MustRegister(writes)
			writes.WithLabelValues("ApplyInstance", "instance-id").Inc()
			generation := uint32(7)
			platform := akuitymock.NewMockClient(gomock.NewController(s.T()))
			platform.EXPECT().GetInstance(gomock.Any(), "instance").DoAndReturn(func(context.Context, string) (*argocdv1.Instance, error) {
				return &argocdv1.Instance{Id: "instance-id", Name: "instance", Generation: generation}, nil
			}).AnyTimes()
			scheme := runtime.NewScheme()
			s.Require().NoError(apis.AddToScheme(scheme))
			reconciles := &sync.Map{}
			var once sync.Once
			kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(mg).
				WithObjects(mg, other).WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					// Advance after waitQuiet has captured its baseline.
					once.Do(func() {
						if tc.akpGeneration != 0 {
							generation = tc.akpGeneration
						}
						if tc.writeTarget != "" {
							writes.WithLabelValues("ApplyInstance", tc.writeTarget).Inc()
						}
						observed := mg.DeepCopy()
						if tc.otherResource {
							observed = other
						}
						if tc.kubeGeneration != 0 {
							observed.Generation = tc.kubeGeneration
							s.Require().NoError(c.Update(ctx, observed))
							synced.ObservedGeneration = tc.kubeGeneration
							observed.SetConditions(synced)
						}
						writer := countingClient{Client: c, reconciles: reconciles}
						for range tc.reconciles {
							s.Require().NoError(writer.Status().Update(ctx, observed))
						}
					})
					return c.Get(ctx, key, obj, opts...)
				},
			}).Build()
			h := &harness{kube: kube, platform: platform, sent: &sync.Map{}, reconciles: reconciles, metrics: metrics}
			err := h.waitQuiet(ctx, mg)
			if tc.wantErr == "deadline" {
				s.ErrorIs(err, context.DeadlineExceeded)
			} else if tc.wantErr != "" {
				s.ErrorContains(err, tc.wantErr)
			} else {
				s.NoError(err)
			}
		})
	}
}

func (s *quietSuite) TestWriteCounterScope() {
	metrics := prometheus.NewRegistry()
	writes := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "akuity_api_client_writes_total"}, []string{"method", "resource_id"})
	metrics.MustRegister(writes)
	writes.WithLabelValues("ApplyInstance", "instance-id").Add(2)
	writes.WithLabelValues("ApplyInstance", "instance-name").Add(3)
	writes.WithLabelValues("SetClusterMaintenanceMode", "instance-id/cluster").Add(5)
	writes.WithLabelValues("ApplyInstance", "instance-id-other").Add(100)
	h := &harness{metrics: metrics}
	count, err := h.apiWrites(&argocdv1.Instance{Id: "instance-id", Name: "instance-name"})
	s.Require().NoError(err)
	s.Equal(float64(10), count)
	_, err = h.apiWrites(&argocdv1.Instance{Id: "missing"})
	s.ErrorContains(err, "no API write metrics")
}
