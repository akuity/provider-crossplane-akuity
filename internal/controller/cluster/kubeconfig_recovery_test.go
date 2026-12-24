package cluster

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/akuityio/provider-crossplane-akuity/apis/core/v1alpha1"
	mockclient "github.com/akuityio/provider-crossplane-akuity/internal/clients/akuity/mock"
	"github.com/akuityio/provider-crossplane-akuity/internal/controller/base"
	"github.com/akuityio/provider-crossplane-akuity/internal/reason"
	"github.com/akuityio/provider-crossplane-akuity/internal/types/test/fixtures"
)

const recoveryManifest = `apiVersion: v1
kind: ConfigMap
metadata:
  name: agent
  namespace: akuity
data:
  state: installed
`

type kubeconfigRecoverySuite struct {
	suite.Suite
	server        *httptest.Server
	external      *external
	akuity        *mockclient.MockClient
	cluster       *v1alpha1.Cluster
	secret        *corev1.Secret
	requests      atomic.Int64
	authorization atomic.Value
	configMap     atomic.Pointer[corev1.ConfigMap]
}

func TestKubeconfigRecovery(t *testing.T) {
	suite.Run(t, new(kubeconfigRecoverySuite))
}

func (s *kubeconfigRecoverySuite) SetupTest() {
	s.requests.Store(0)
	s.authorization.Store("")
	s.configMap.Store(nil)
	s.server = httptest.NewTLSServer(http.HandlerFunc(s.serveTarget))
	s.T().Cleanup(s.server.Close)
	tokenFile := filepath.Join(s.T().TempDir(), "token")
	s.Require().NoError(os.WriteFile(tokenFile, []byte("file-token"), 0o600))
	s.secret = &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeconfig", Namespace: "default"},
		Data:       map[string][]byte{"kubeconfig": s.kubeconfig(clientcmdapi.AuthInfo{TokenFile: tokenFile})},
	}
	s.external, s.akuity = newExt(s.T(), fake.NewClientBuilder().WithObjects(s.secret))
	s.external.TerminalWrites = base.NewTerminalWriteGuard()
	s.cluster = fixtures.CrossplaneManagedCluster.DeepCopy()
	s.cluster.ObjectMeta = metav1.ObjectMeta{Name: "cluster", Namespace: "default", UID: "kubeconfig-recovery"}
	meta.SetExternalName(s.cluster, fixtures.ClusterName)
	s.cluster.Spec.ForProvider.EnableInClusterKubeConfig = false
	s.cluster.Spec.ForProvider.KubeConfigSecretRef = xpv2.SecretReference{Name: s.secret.Name, Namespace: s.secret.Namespace}
	s.cluster.Spec.ForProvider.Namespace = "akuity"
	s.cluster.Spec.ForProvider.RemoveAgentResourcesOnDestroy = true
}

func (s *kubeconfigRecoverySuite) TestCreateRecoversAfterSecretChange() {
	before := s.cluster.DeepCopy()
	expectClusterAbsent(s.akuity)
	s.akuity.EXPECT().ApplyInstance(ctx, gomock.Any()).Return(nil).Times(1)
	s.akuity.EXPECT().GetClusterManifests(ctx, fixtures.InstanceID, fixtures.ClusterName).Return(recoveryManifest, nil).Times(2)
	s.akuity.EXPECT().DeleteCluster(ctx, fixtures.InstanceID, fixtures.ClusterName).Return(nil).Times(1)

	_, err := s.external.Create(ctx, s.cluster)
	s.Require().ErrorContains(err, "kubeconfig must carry credentials inline, but sets tokenFile")
	s.Require().True(reason.IsTerminal(err))
	s.Require().True(s.external.HasTerminalWriteResource(s.cluster, v1alpha1.ClusterGroupVersionKind))

	_, err = s.external.Observe(ctx, s.cluster)
	s.Require().True(reason.IsTerminal(err), "the unchanged Secret must keep the failed create suppressed")
	s.Equal(int64(0), s.requests.Load())
	s.Nil(s.configMap.Load())

	s.secret.Data["kubeconfig"] = s.kubeconfig(clientcmdapi.AuthInfo{Token: "inline-token"})
	s.Require().NoError(s.external.Kube.Update(ctx, s.secret))
	expectClusterAbsent(s.akuity)
	expectClusterAbsent(s.akuity)
	s.akuity.EXPECT().ApplyInstance(ctx, gomock.Any()).Return(nil).Times(1)
	s.akuity.EXPECT().GetClusterManifests(ctx, fixtures.InstanceID, fixtures.ClusterName).Return(recoveryManifest, nil).Times(1)

	observation, err := s.external.Observe(ctx, s.cluster)
	s.Require().NoError(err)
	s.False(observation.ResourceExists)
	s.False(s.external.HasTerminalWriteResource(s.cluster, v1alpha1.ClusterGroupVersionKind))
	_, err = s.external.Create(ctx, s.cluster)
	s.Require().NoError(err)
	s.Require().NotNil(s.configMap.Load())
	s.Equal("installed", s.configMap.Load().Data["state"])
	s.Equal("Bearer inline-token", s.authorization.Load())
	s.Equal(before.Spec, s.cluster.Spec, "recovery must not require a managed resource spec edit")
}

func (s *kubeconfigRecoverySuite) TestDeleteRecoversWithLocalCredentialsAllowed() {
	before := s.cluster.DeepCopy()
	s.configMap.Store(&corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "akuity"},
		Data:       map[string]string{"state": "installed"},
	})
	s.akuity.EXPECT().GetClusterManifests(ctx, fixtures.InstanceID, fixtures.ClusterName).Return(recoveryManifest, nil).Times(2)

	_, err := s.external.Delete(ctx, s.cluster)
	s.Require().ErrorContains(err, "kubeconfig must carry credentials inline, but sets tokenFile")
	s.Require().NotNil(s.configMap.Load())
	s.Equal(int64(0), s.requests.Load())

	allowed := &external{ExternalClient: s.external.ExternalClient, allowLocalKubeconfigCredentials: true}
	s.akuity.EXPECT().DeleteCluster(ctx, fixtures.InstanceID, fixtures.ClusterName).
		DoAndReturn(func(context.Context, string, string) error {
			s.Nil(s.configMap.Load(), "target resources must be removed before the platform cluster")
			return nil
		}).Times(1)
	_, err = allowed.Delete(ctx, s.cluster)
	s.Require().NoError(err)
	s.Nil(s.configMap.Load())
	s.Equal("Bearer file-token", s.authorization.Load())
	s.Equal(before.Spec, s.cluster.Spec)
}

func (s *kubeconfigRecoverySuite) kubeconfig(auth clientcmdapi.AuthInfo) []byte {
	s.T().Helper()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.server.Certificate().Raw})
	data, err := clientcmd.Write(clientcmdapi.Config{
		Clusters:       map[string]*clientcmdapi.Cluster{"target": {Server: s.server.URL, CertificateAuthorityData: ca}},
		AuthInfos:      map[string]*clientcmdapi.AuthInfo{"target": &auth},
		Contexts:       map[string]*clientcmdapi.Context{"target": {Cluster: "target", AuthInfo: "target"}},
		CurrentContext: "target",
	})
	s.Require().NoError(err)
	return data
}

func (s *kubeconfigRecoverySuite) serveTarget(w http.ResponseWriter, r *http.Request) {
	s.requests.Add(1)
	s.authorization.Store(r.Header.Get("Authorization"))
	var response any
	switch r.URL.Path {
	case "/api":
		response = &metav1.APIVersions{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIVersions"}, Versions: []string{"v1"}}
	case "/apis":
		response = &metav1.APIGroupList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIGroupList"}, Groups: []metav1.APIGroup{}}
	case "/api/v1":
		response = &metav1.APIResourceList{
			TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "APIResourceList"}, GroupVersion: "v1",
			APIResources: []metav1.APIResource{{Name: "configmaps", Kind: "ConfigMap", Namespaced: true, Verbs: metav1.Verbs{"get", "patch", "delete"}}},
		}
	case "/api/v1/namespaces/akuity/configmaps/agent":
		switch r.Method {
		case http.MethodPatch:
			cm := new(corev1.ConfigMap)
			if err := json.NewDecoder(r.Body).Decode(cm); err != nil {
				s.T().Errorf("decode target ConfigMap: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			s.configMap.Store(cm)
			response = cm
		case http.MethodDelete:
			s.configMap.Store(nil)
			response = &metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: metav1.StatusSuccess}
		case http.MethodGet:
			if cm := s.configMap.Load(); cm != nil {
				response = cm
			} else {
				status := apierrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, "agent").ErrStatus
				status.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				response = status
			}
		}
	}
	if response == nil {
		s.T().Errorf("unexpected target request: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		s.T().Errorf("encode target response: %v", err)
	}
}
