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

package config

import (
	"context"
	"errors"
	"net/url"

	xpevent "github.com/crossplane/crossplane-runtime/v2/pkg/event"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	apisv1alpha1 "github.com/akuityio/provider-crossplane-akuity/apis/v1alpha1"
)

const reasonInsecureConnection xpevent.Reason = "InsecureConnection"

var (
	errPlainHTTP     = errors.New("serverUrl uses HTTP, so API credentials are sent without encryption")
	errSkipTLSVerify = errors.New("skipTlsVerify is true, so the provider does not verify the server's certificate")
)

func connectionWarning(spec apisv1alpha1.ProviderConfigSpec) error {
	if u, err := url.Parse(spec.ServerURL); err == nil && u.Scheme == "http" {
		return errPlainHTTP
	}
	if spec.SkipTLSVerify {
		return errSkipTLSVerify
	}
	return nil
}

type connectionWarner struct {
	inner  reconcile.Reconciler
	client client.Reader
	record xpevent.Recorder
}

func (w *connectionWarner) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	pc := &apisv1alpha1.ProviderConfig{}
	if err := w.client.Get(ctx, req.NamespacedName, pc); err == nil && !meta.WasDeleted(pc) {
		if warning := connectionWarning(pc.Spec); warning != nil {
			w.record.Event(pc, xpevent.Warning(reasonInsecureConnection, warning))
		}
	}
	return w.inner.Reconcile(ctx, req)
}
