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
	"fmt"
	"slices"
	"strings"

	"github.com/crossplane/crossplane-runtime/v2/pkg/feature"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// FeatureLocalKubeconfigCredentials allows kubeconfig Secrets to reference local
// files or use credential plugins in the provider pod.
const FeatureLocalKubeconfigCredentials feature.Flag = "LocalKubeconfigCredentials"

// validateKubeconfig checks the cluster and user selected by client-go.
// Local file references and credential plugins are rejected because they are
// resolved or run inside the provider pod.
func validateKubeconfig(cfg *clientcmdapi.Config) error {
	var clusterName, userName string
	if current := cfg.Contexts[cfg.CurrentContext]; current != nil {
		clusterName, userName = current.Cluster, current.AuthInfo
	}
	found := map[string]bool{}
	if cluster := cfg.Clusters[clusterName]; cluster != nil && cluster.CertificateAuthority != "" {
		found["certificate-authority"] = true
	}
	if user := cfg.AuthInfos[userName]; user != nil {
		if user.ClientCertificate != "" {
			found["client-certificate"] = true
		}
		if user.ClientKey != "" {
			found["client-key"] = true
		}
		if user.TokenFile != "" {
			found["tokenFile"] = true
		}
		if user.AuthProvider != nil {
			found["auth-provider"] = true
		}
		if user.Exec != nil {
			found["exec"] = true
		}
	}
	if len(found) == 0 {
		return nil
	}
	fields := make([]string, 0, len(found))
	for field := range found {
		fields = append(fields, field)
	}
	slices.Sort(fields)
	return fmt.Errorf("kubeconfig must carry credentials inline, but sets %s", strings.Join(fields, ", "))
}
