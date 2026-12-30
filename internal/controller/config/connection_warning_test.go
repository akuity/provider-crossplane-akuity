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
	"testing"

	xpevent "github.com/crossplane/crossplane-runtime/v2/pkg/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	apisv1alpha1 "github.com/akuityio/provider-crossplane-akuity/apis/v1alpha1"
)

func TestConnectionWarning(t *testing.T) {
	for name, tc := range map[string]struct {
		serverURL     string
		skipTLSVerify bool
		want          error
	}{
		"default":                 {},
		"https":                   {serverURL: "https://akuity.example"},
		"http":                    {serverURL: "http://portal.example.svc", want: errPlainHTTP},
		"http upper case":         {serverURL: "HTTP://portal.example.svc", want: errPlainHTTP},
		"default skipTlsVerify":   {skipTLSVerify: true, want: errSkipTLSVerify},
		"https skipTlsVerify":     {serverURL: "https://akuity.example", skipTLSVerify: true, want: errSkipTLSVerify},
		"http with skipTlsVerify": {serverURL: "http://portal.example.svc", skipTLSVerify: true, want: errPlainHTTP},
	} {
		t.Run(name, func(t *testing.T) {
			spec := apisv1alpha1.ProviderConfigSpec{ServerURL: tc.serverURL, SkipTLSVerify: tc.skipTLSVerify}
			assert.Equal(t, tc.want, connectionWarning(spec))
		})
	}
}

type eventLog []xpevent.Event

func (l *eventLog) Event(_ runtime.Object, e xpevent.Event) { *l = append(*l, e) }

func (l *eventLog) WithAnnotations(...string) xpevent.Recorder { return l }

func TestConnectionWarner(t *testing.T) {
	const serverURL = "http://portal.example.svc"
	s := runtime.NewScheme()
	require.NoError(t, apisv1alpha1.SchemeBuilder.AddToScheme(s))

	for name, tc := range map[string]struct {
		pc   *apisv1alpha1.ProviderConfig
		want []xpevent.Event
	}{
		"http": {
			pc:   &apisv1alpha1.ProviderConfig{Spec: apisv1alpha1.ProviderConfigSpec{ServerURL: serverURL}},
			want: []xpevent.Event{xpevent.Warning(reasonInsecureConnection, errPlainHTTP)},
		},
		"https": {
			pc: &apisv1alpha1.ProviderConfig{Spec: apisv1alpha1.ProviderConfigSpec{ServerURL: "https://akuity.example"}},
		},
		"not found": {},
	} {
		t.Run(name, func(t *testing.T) {
			kube := fake.NewClientBuilder().WithScheme(s)
			if tc.pc != nil {
				tc.pc.ObjectMeta = metav1.ObjectMeta{Name: "default"}
				kube = kube.WithObjects(tc.pc)
			}
			var events eventLog
			inner := 0
			w := &connectionWarner{
				inner: reconcile.Func(func(context.Context, reconcile.Request) (reconcile.Result, error) {
					inner++
					return reconcile.Result{}, nil
				}),
				client: kube.Build(),
				record: &events,
			}

			_, err := w.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: "default"}})
			require.NoError(t, err)
			assert.Equal(t, 1, inner, "the usage reconciler must still run")
			assert.Equal(t, tc.want, []xpevent.Event(events))
			for _, e := range events {
				assert.NotContains(t, e.Message, serverURL)
			}
		})
	}
}
