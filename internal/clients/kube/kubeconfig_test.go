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

package kube

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	inlineCluster = "certificate-authority-data: ZmFrZQ=="
	inlineUser    = "token: inline-token"
)

// testKubeconfig has two contexts, "target" and "other"; "target" is current.
func testKubeconfig(cluster, user, otherCluster, otherUser string) []byte {
	return fmt.Appendf(nil, `
apiVersion: v1
kind: Config
clusters:
- name: target
  cluster:
    server: https://target.example.com
    %s
- name: other
  cluster:
    server: https://other.example.com
    %s
users:
- name: target
  user:
    %s
- name: other
  user:
    %s
contexts:
- name: target
  context:
    cluster: target
    user: target
- name: other
  context:
    cluster: other
    user: other
current-context: target
`, cluster, otherCluster, user, otherUser)
}

func otherCurrent(kubeconfig []byte) []byte {
	return bytes.Replace(kubeconfig, []byte("current-context: target"), []byte("current-context: other"), 1)
}

func TestValidateKubeconfig(t *testing.T) {
	const exec = "exec: {apiVersion: client.authentication.k8s.io/v1, command: example-plugin, interactiveMode: Never}"
	for name, tc := range map[string]struct {
		kubeconfig []byte
		want       string
	}{
		"inline credentials":    {testKubeconfig(inlineCluster, inlineUser, inlineCluster, "client-certificate-data: ZmFrZQ==\n    client-key-data: ZmFrZQ=="), ""},
		"certificate-authority": {testKubeconfig("certificate-authority: /example/ca.crt", inlineUser, inlineCluster, inlineUser), "certificate-authority"},
		"client-certificate":    {testKubeconfig(inlineCluster, "client-certificate: /example/tls.crt", inlineCluster, inlineUser), "client-certificate"},
		"client-key":            {testKubeconfig(inlineCluster, "client-key: /example/tls.key", inlineCluster, inlineUser), "client-key"},
		"tokenFile":             {testKubeconfig(inlineCluster, "tokenFile: /example/token", inlineCluster, inlineUser), "tokenFile"},
		"auth-provider":         {testKubeconfig(inlineCluster, "auth-provider: {name: example}", inlineCluster, inlineUser), "auth-provider"},
		"exec":                  {testKubeconfig(inlineCluster, exec, inlineCluster, inlineUser), "exec"},
		"other context":         {testKubeconfig(inlineCluster, inlineUser, "certificate-authority: /example/ca.crt", "tokenFile: /example/token"), ""},
		"other context current": {otherCurrent(testKubeconfig(inlineCluster, inlineUser, "certificate-authority: /example/ca.crt", "tokenFile: /example/token")), "certificate-authority, tokenFile"},
		"several fields":        {testKubeconfig("certificate-authority: /example/ca.crt", "tokenFile: /example/token", inlineCluster, exec), "certificate-authority, tokenFile"},
		"no current context": {[]byte(`
apiVersion: v1
kind: Config
clusters:
- name: ""
  cluster:
    server: https://target.example.com
users:
- name: ""
  user:
    tokenFile: /example/token
`), "tokenFile"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := clientcmd.Load(tc.kubeconfig)
			require.NoError(t, err)

			err = validateKubeconfig(cfg)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, "kubeconfig must carry credentials inline, but sets "+tc.want)
		})
	}
}

func TestRestConfig_Kubeconfig(t *testing.T) {
	target := TargetKubeConfig{SecretName: "kubeconfig", SecretNamespace: "default"}
	restConfig := func(t *testing.T, target TargetKubeConfig, kubeconfig []byte) (string, error) {
		t.Helper()
		kc := fake.NewClientBuilder().WithObjects(&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: target.SecretName, Namespace: target.SecretNamespace},
			Data:       map[string][]byte{"kubeconfig": kubeconfig},
		}).Build()
		cfg, err := RestConfig(context.Background(), kc, target)
		if err != nil {
			return "", err
		}
		return cfg.Host, nil
	}
	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("file-token"), 0o600))
	localFile := testKubeconfig(inlineCluster, "tokenFile: "+tokenFile, inlineCluster, inlineUser)

	t.Run("inline credentials", func(t *testing.T) {
		host, err := restConfig(t, target, testKubeconfig(inlineCluster, inlineUser, inlineCluster, inlineUser))
		require.NoError(t, err)
		assert.Equal(t, "https://target.example.com", host)
	})

	t.Run("local file in another context", func(t *testing.T) {
		host, err := restConfig(t, target, testKubeconfig(inlineCluster, inlineUser, inlineCluster, "tokenFile: /example/token"))
		require.NoError(t, err)
		assert.Equal(t, "https://target.example.com", host)
	})

	t.Run("local file", func(t *testing.T) {
		_, err := restConfig(t, target, localFile)
		require.EqualError(t, err, "secret default/kubeconfig: kubeconfig must carry credentials inline, but sets tokenFile")
	})

	t.Run("local file allowed", func(t *testing.T) {
		allowed := target
		allowed.AllowLocalCredentials = true
		host, err := restConfig(t, allowed, localFile)
		require.NoError(t, err)
		assert.Equal(t, "https://target.example.com", host)
	})
}
