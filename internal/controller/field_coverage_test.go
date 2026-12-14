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

package controller

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	generated "github.com/akuityio/provider-crossplane-akuity/internal/types/generated/crossplane/v1alpha1"
)

// TestHandWrittenConvertersCoverGeneratedFields fails when a field of a generated type is not
// named by a function that copies that type field by field. Such a function drops a new field
// without any error, so a field it leaves out on purpose is listed in ignored with the reason.
//
// The check is by name: a field counts as covered when the function names it. A nested field
// counts when a function of the file that mentions its type names it, or when the file names it
// and no function mentions the type. Types that only the generated converters copy are not checked.
//
// A function is checked only when it has a case here: add one for a new function that copies
// a generated type field by field.
func TestHandWrittenConvertersCoverGeneratedFields(t *testing.T) {
	const (
		notCopied  = "the platform returns it and this function does not copy it"
		customSize = "the platform has no such field: SpecToAPI turns it into size and kustomization"
		notSent    = "the platform accepts it and this function does not send it"
	)
	cases := map[string]struct {
		root reflect.Type
		file string
		fn   string
		// nested checks nested fields in functions that mention their type, falling back to the whole file.
		// Without it the nested types are left to the generated converters.
		nested bool
		// whole lists nested fields that a Go type conversion copies: the field must be named,
		// and the compiler checks the fields below it.
		whole   []string
		ignored map[string]string
	}{
		"Cluster observation": {
			root: reflect.TypeFor[generated.ClusterData](), file: "../types/observation/cluster.go", fn: "clusterData", nested: true,
			ignored: map[string]string{
				"CustomAgentSizeConfig": customSize,
				"UseLocalRepoCreds":     notCopied,
				"Connectivity":          notCopied,
				"CustomCaBundle":        notCopied,
				"Federation":            notCopied,
			},
		},
		"Cluster observation spec": {
			root: reflect.TypeFor[generated.ClusterSpec](), file: "../types/observation/cluster.go", fn: "Cluster",
		},
		"Cluster Get fallback": {
			root: reflect.TypeFor[generated.ClusterData](), file: "cluster/convert.go", fn: "APIToSpec", nested: true,
			ignored: map[string]string{
				"CustomAgentSizeConfig": customSize,
				"UseLocalRepoCreds":     notCopied,
				"Connectivity":          notCopied,
				"CustomCaBundle":        notCopied,
			},
		},
		"Cluster spec from Get": {
			root: reflect.TypeFor[generated.ClusterSpec](), file: "cluster/convert.go", fn: "APIToSpec",
		},
		"Cluster spec from Export": {
			root: reflect.TypeFor[generated.ClusterSpec](), file: "cluster/convert.go", fn: "wireToSpec",
		},
		"Cluster spec to Apply": {
			root: reflect.TypeFor[generated.ClusterSpec](), file: "cluster/convert.go", fn: "SpecToAPI",
		},
		"Instance spec and observation": {
			root: reflect.TypeFor[generated.InstanceSpec](), file: "../types/observation/instance.go", fn: "InstanceArgoCDSpec", nested: true,
			ignored: map[string]string{
				"PreferControlPlaneRepoServer":                  notCopied,
				"TerminationProtectionEnabled":                  notCopied,
				"TerminationProtectionNotes":                    notCopied,
				"Connectivity":                                  notCopied,
				"McpServer":                                     notCopied,
				"AppsetNewGitFileGlobbingEnabled":               notCopied,
				"AppsetScmConfig":                               notCopied,
				"AppsetInAnyNamespaceEnabled":                   notCopied,
				"ClusterCustomizationDefaults.Connectivity":     notCopied,
				"ClusterCustomizationDefaults.CustomCaBundle":   notCopied,
				"ClusterCustomizationDefaults.Size":             notCopied,
				"ClusterCustomizationDefaults.AutoscalerConfig": notCopied,
				"KubeVisionConfig.AiConfig":                     notCopied,
				"KubeVisionConfig.AdditionalAttributes":         notCopied,
			},
		},
		"Instance spec from Get": {
			root: reflect.TypeFor[generated.ArgoCDSpec](), file: "../types/observation/instance.go", fn: "InstanceArgoCD",
		},
		"Instance spec to Apply": {
			root: reflect.TypeFor[generated.ArgoCDSpec](), file: "instance/convert.go", fn: "specToArgoCDPB",
		},
		"Instance rate limiting to Apply": {
			root: reflect.TypeFor[generated.AppReconciliationsRateLimiting](), file: "instance/convert.go", fn: "specToAppReconciliationsRateLimiting", nested: true,
		},
		"Instance plugins to Apply": {
			root: reflect.TypeFor[generated.ConfigManagementPlugin](), file: "instance/convert.go", fn: "specToConfigManagementPluginsPB", nested: true,
			whole:   []string{"Spec.Init", "Spec.Generate", "Spec.Discover.Find", "Spec.Parameters.Dynamic"},
			ignored: map[string]string{"Spec.ProvideGitCreds": notSent},
		},
		"Instance plugins from Export": {
			root: reflect.TypeFor[generated.ConfigManagementPlugin](), file: "../types/observation/instance.go", fn: "ConfigManagementPlugins", nested: true,
			ignored: map[string]string{"Spec.ProvideGitCreds": notCopied},
		},
		"Cluster custom size to kustomization": {
			root: reflect.TypeFor[generated.ClusterCustomAgentSizeConfig](), file: "cluster/custom_size.go", fn: "generateClusterCustomSizeKustomization", nested: true,
		},
		"KargoAgent custom size to kustomization": {
			root: reflect.TypeFor[generated.KargoAgentCustomAgentSizeConfig](), file: "kargoagent/custom_size.go", fn: "generateKargoAgentCustomSizeKustomization", nested: true,
		},
		"InstanceIpAllowList entries from Get": {
			root: reflect.TypeFor[generated.IPAllowListEntry](), file: "instanceipallowlist/instanceipallowlist.go", fn: "pbEntriesToSpec",
		},
		"InstanceIpAllowList entries to Patch": {
			root: reflect.TypeFor[generated.IPAllowListEntry](), file: "instanceipallowlist/instanceipallowlist.go", fn: "instanceIPAllowListPatchEntries",
		},
		"KargoAgent spec from Get": {
			root: reflect.TypeFor[generated.KargoAgentSpec](), file: "kargoagent/convert.go", fn: "apiToSpec",
		},
		"KargoAgent spec from Export": {
			root: reflect.TypeFor[generated.KargoAgentSpec](), file: "kargoagent/convert.go", fn: "wireToSpec",
		},
		"KargoAgent spec to Apply": {
			root: reflect.TypeFor[generated.KargoAgentSpec](), file: "kargoagent/convert.go", fn: "SpecToAPI",
		},
		"KargoInstance spec from Get": {
			root: reflect.TypeFor[generated.KargoSpec](), file: "kargoinstance/convert.go", fn: "apiToSpec",
			ignored: map[string]string{"Shard": notCopied},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			inFunc, inFile, byType := identifiers(t, tc.file, tc.fn)
			require.NotEmpty(t, inFunc, "%s has no function %s", tc.file, tc.fn)

			unused := map[string]bool{}
			for path := range tc.ignored {
				unused[path] = true
			}
			for _, path := range tc.whole {
				unused[path] = true
			}
			var missing, copied []string
			var visit func(typ reflect.Type, path string, named map[string]bool)
			visiting := map[reflect.Type]bool{}
			visit = func(typ reflect.Type, path string, named map[string]bool) {
				if visiting[typ] {
					return
				}
				visiting[typ] = true
				defer delete(visiting, typ)
				for field := range typ.Fields() {
					fieldPath := path + field.Name
					if _, ok := tc.ignored[fieldPath]; ok {
						delete(unused, fieldPath)
						// Only for the root type: a nested field's name can be in the file for another type.
						if path == "" && named[field.Name] {
							copied = append(copied, fieldPath)
						}
						continue
					}
					whole := slices.Contains(tc.whole, fieldPath)
					delete(unused, fieldPath)
					if !named[field.Name] {
						missing = append(missing, fieldPath)
						continue
					}
					if whole {
						continue
					}
					if elem := structOf(field.Type); tc.nested && elem != nil && elem.PkgPath() == tc.root.PkgPath() {
						inType, ok := byType[elem.Name()]
						if !ok {
							inType = inFile
						}
						visit(elem, fieldPath+".", inType)
					}
				}
			}
			visit(tc.root, "", inFunc)

			assert.Empty(t, missing, "%s in %s does not copy these fields of %s; copy them, or add them to ignored with the reason", tc.fn, tc.file, tc.root.Name())
			assert.Empty(t, unused, "ignored or whole lists fields that %s does not have", tc.root.Name())
			assert.Empty(t, copied, "ignored lists fields that %s names; remove them from ignored", tc.file)
		})
	}
}

// identifiers returns the field names that function fn of the Go file names, those the whole file
// names, and for each type of an imported package those named by the functions that mention the type.
func identifiers(t *testing.T, file, fn string) (inFunc, inFile map[string]bool, byType map[string]map[string]bool) {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	require.NoError(t, err)

	packages := map[string]bool{}
	for _, imp := range parsed.Imports {
		name := path.Base(strings.Trim(imp.Path.Value, `"`))
		if imp.Name != nil {
			name = imp.Name.Name
		}
		packages[name] = true
	}
	collect := func(root ast.Node) (names, types map[string]bool) {
		names, types = map[string]bool{}, map[string]bool{}
		ast.Inspect(root, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				names[x.Sel.Name] = true
				if pkg, ok := x.X.(*ast.Ident); ok && packages[pkg.Name] {
					types[x.Sel.Name] = true
				}
			case *ast.KeyValueExpr:
				if id, ok := x.Key.(*ast.Ident); ok {
					names[id.Name] = true
				}
			}
			return true
		})
		return names, types
	}
	byType = map[string]map[string]bool{}
	for _, decl := range parsed.Decls {
		f, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		names, types := collect(f)
		if f.Recv == nil && f.Name.Name == fn {
			inFunc = names
		}
		for typ := range types {
			if byType[typ] == nil {
				byType[typ] = map[string]bool{}
			}
			maps.Copy(byType[typ], names)
		}
	}
	inFile, _ = collect(parsed)
	return inFunc, inFile, byType
}

// structOf returns the struct type that typ is, points to or holds as elements, or nil.
func structOf(typ reflect.Type) reflect.Type {
	for {
		switch typ.Kind() { //nolint:exhaustive
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			typ = typ.Elem()
		case reflect.Struct:
			return typ
		default:
			return nil
		}
	}
}
