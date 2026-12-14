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
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	kargov1 "github.com/akuity/api-client-go/pkg/api/gen/kargo/v1"
	health "github.com/akuity/api-client-go/pkg/api/gen/types/status/health/v1"
	"github.com/akuityio/provider-crossplane-akuity/apis/core/v1alpha1"
	mockclient "github.com/akuityio/provider-crossplane-akuity/internal/clients/akuity/mock"
	"github.com/akuityio/provider-crossplane-akuity/internal/controller/base"
	"github.com/akuityio/provider-crossplane-akuity/internal/secrets"
	crossplanetypes "github.com/akuityio/provider-crossplane-akuity/internal/types/generated/crossplane/v1alpha1"
)

const (
	inlineDexKey    = "CLIENT_SECRET"
	inlineDexValue  = "inline-dex-value-1"
	inlineDexConfig = "connectors: []"
)

// inlineDexHarness reconciles a KargoInstance that sets the inline
// spec.oidcConfig.dexConfigSecret, with debug logging captured.
type inlineDexHarness struct {
	e       *external
	ki      *v1alpha1.KargoInstance
	applies int
	log     bytes.Buffer
}

type inlineDexExport int

const (
	inlineDexExportOK inlineDexExport = iota
	inlineDexExportFails
	inlineDexExportWithoutOidcConfig
)

// Export omits dexConfigSecret; Get returns its keys with empty values.
func newInlineDexHarness(t *testing.T, mode inlineDexExport) *inlineDexHarness {
	t.Helper()
	h := &inlineDexHarness{ki: newKI()}
	mc := mockclient.NewMockClient(gomock.NewController(t))
	h.e = &external{ExternalClient: base.ExternalClient{
		Client: mc,
		Logger: logging.NewLogrLogger(zap.New(zap.UseDevMode(true), zap.WriteTo(&h.log))),
	}}

	meta.SetExternalName(h.ki, "ki")
	h.ki.Spec.ForProvider.Kargo.OidcConfig = &crossplanetypes.KargoOidcConfig{
		Enabled:         new(true),
		DexEnabled:      new(true),
		DexConfig:       inlineDexConfig,
		DexConfigSecret: map[string]crossplanetypes.Value{inlineDexKey: {Value: new(inlineDexValue)}},
	}

	mc.EXPECT().GetKargoInstance(gomock.Any(), "ki").Return(&kargov1.KargoInstance{
		Id:           "id-1",
		Name:         "ki",
		Version:      "v1.0.0",
		HealthStatus: &health.Status{Code: health.StatusCode_STATUS_CODE_HEALTHY},
		OidcConfig: &kargov1.KargoOidcConfig{
			Enabled:         true,
			DexEnabled:      true,
			DexConfig:       inlineDexConfig,
			DexConfigSecret: map[string]*kargov1.KargoOidcConfig_Value{inlineDexKey: {Value: new("")}},
		},
	}, nil).AnyTimes()

	export := mc.EXPECT().ExportKargoInstance(gomock.Any(), "id-1", "ws-cached").AnyTimes()
	switch mode {
	case inlineDexExportFails:
		export.Return(nil, errors.New("export down"))
	case inlineDexExportWithoutOidcConfig:
		export.Return(&kargov1.ExportKargoInstanceResponse{
			Kargo: mustKargoStruct(t, map[string]any{"version": "v1.0.0"}),
		}, nil)
	default:
		export.Return(&kargov1.ExportKargoInstanceResponse{
			Kargo: mustKargoStruct(t, map[string]any{
				"version": "v1.0.0",
				"oidcConfig": map[string]any{
					"enabled":    true,
					"dexEnabled": true,
					"dexConfig":  inlineDexConfig,
				},
			}),
		}, nil)
	}

	mc.EXPECT().ApplyKargoInstance(gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, *kargov1.ApplyKargoInstanceRequest) error {
			h.applies++
			return nil
		}).AnyTimes()
	return h
}

// poll runs Observe, then Update when Observe reports drift, as the
// managed reconciler does on each poll.
func (h *inlineDexHarness) poll(t *testing.T, times int) {
	t.Helper()
	for range times {
		obs, err := h.e.Observe(context.Background(), h.ki)
		require.NoError(t, err)
		if !obs.ResourceUpToDate {
			_, err = h.e.Update(context.Background(), h.ki)
			require.NoError(t, err)
		}
	}
}

func TestInlineDexSecret_AppliedOnceUntilItChanges(t *testing.T) {
	for name, mode := range map[string]inlineDexExport{"export": inlineDexExportOK, "get fallback": inlineDexExportFails} {
		t.Run(name, func(t *testing.T) {
			h := newInlineDexHarness(t, mode)

			h.poll(t, 4)
			assert.Equal(t, 1, h.applies, "the first poll records the hash; later polls must not apply")

			h.ki.Spec.ForProvider.Kargo.OidcConfig.DexConfigSecret[inlineDexKey] = crossplanetypes.Value{Value: new("inline-dex-value-2")}
			h.poll(t, 4)
			assert.Equal(t, 2, h.applies, "a changed value must apply exactly once")

			h.ki.Spec.ForProvider.Kargo.OidcConfig.DexConfigSecret[inlineDexKey] = crossplanetypes.Value{Value: new("")}
			h.poll(t, 4)
			assert.Equal(t, 3, h.applies, "setting an empty value must apply exactly once")

			h.ki.Spec.ForProvider.Kargo.OidcConfig.DexConfigSecret[inlineDexKey] = crossplanetypes.Value{}
			h.poll(t, 4)
			assert.Equal(t, 4, h.applies, "a key without a value must apply exactly once")

			status, err := json.Marshal(h.ki.Status)
			require.NoError(t, err)
			assert.NotContains(t, string(status), "inline-dex-value")
			assert.NotContains(t, h.log.String(), "inline-dex-value")
		})
	}
}

func TestInlineDexSecret_NotLoggedWhenExportOmitsOidcConfig(t *testing.T) {
	h := newInlineDexHarness(t, inlineDexExportWithoutOidcConfig)

	h.poll(t, 2)

	require.Contains(t, h.log.String(), "drift detected")
	assert.NotContains(t, h.log.String(), "inline-dex-value")
	assert.Equal(t, inlineDexValue, *h.ki.Spec.ForProvider.Kargo.OidcConfig.DexConfigSecret[inlineDexKey].Value)
}

func TestResolvedKargoSecretsHash_InlineDexSecret(t *testing.T) {
	kargo := kargoResolvedSecret{Namespace: "ns", Name: "kargo", Data: map[string]string{"adminPasswordHash": "x"}}
	withoutInline := resolvedKargoSecrets{Kargo: kargo}
	inline := map[string]crossplanetypes.Value{inlineDexKey: {Value: new(inlineDexValue)}}
	withInline := resolvedKargoSecrets{Kargo: kargo, DexConfigInline: inline}

	// A resource without the inline field keeps the digest it has stored.
	assert.Equal(t,
		secrets.Hash(map[string]string{"kargo": kargoHashOne(kargo), "dex": "", "repoCreds": ""}),
		withoutInline.Hash())
	assert.NotEqual(t, withoutInline.Hash(), withInline.Hash())
	assert.Empty(t, resolvedKargoSecrets{}.Hash())
	assert.NotEmpty(t, resolvedKargoSecrets{DexConfigInline: inline}.Hash())
}
