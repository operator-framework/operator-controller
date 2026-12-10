/*
Copyright 2026.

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

package v1

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func archiveManifest(name string) map[string]any {
	return map[string]any{
		"apiVersion": "example.com/v1",
		"kind":       "Widget",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{"settings": map[string]any{"color": "blue"}},
	}
}

func archiveManifests(count int) []any {
	manifests := make([]any, count)
	for i := range manifests {
		manifests[i] = archiveManifest(fmt.Sprintf("widget-%d", i))
	}
	return manifests
}

func inlineArchiveSpec(manifests ...any) map[string]any {
	return map[string]any{"type": "InlineManifests", "manifests": manifests}
}

// Use an unstructured object so omitted and empty fields are sent as written.
func newArchive(spec map[string]any) *unstructured.Unstructured {
	archive := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": GroupVersion.String(),
		"kind":       "ClusterObjectArchive",
		"metadata":   map[string]any{"generateName": "archive-"},
	}}
	if spec != nil {
		archive.Object["spec"] = spec
	}
	return archive
}

func TestClusterObjectArchiveCreateValidation(t *testing.T) {
	c := newClient(t)
	for _, tc := range []struct {
		name    string
		spec    map[string]any
		wantErr string
	}{
		{name: "one manifest with unknown nested fields", spec: inlineArchiveSpec(archiveManifest("widget"))},
		{name: "256 manifests", spec: inlineArchiveSpec(archiveManifests(256)...)},
		{name: "duplicate identities are allowed", spec: inlineArchiveSpec(archiveManifest("widget"), archiveManifest("widget"))},
		{name: "missing spec", wantErr: "spec: Required value"},
		{
			name:    "missing type",
			spec:    map[string]any{"manifests": archiveManifests(1)},
			wantErr: "spec.type: Required value",
		},
		{
			name:    "unsupported type",
			spec:    map[string]any{"type": "Unknown", "manifests": archiveManifests(1)},
			wantErr: "spec.type: Unsupported value",
		},
		{
			name:    "missing manifests",
			spec:    map[string]any{"type": "InlineManifests"},
			wantErr: "manifests is required",
		},
		{name: "empty manifests", spec: inlineArchiveSpec(archiveManifests(0)...), wantErr: "spec.manifests"},
		{name: "257 manifests", spec: inlineArchiveSpec(archiveManifests(257)...), wantErr: "spec.manifests"},
		{
			name:    "missing apiVersion",
			spec:    inlineArchiveSpec(map[string]any{"kind": "Widget", "metadata": map[string]any{"name": "widget"}}),
			wantErr: "apiVersion",
		},
		{
			name:    "empty apiVersion",
			spec:    inlineArchiveSpec(map[string]any{"apiVersion": "", "kind": "Widget", "metadata": map[string]any{"name": "widget"}}),
			wantErr: "apiVersion",
		},
		{
			name:    "missing kind",
			spec:    inlineArchiveSpec(map[string]any{"apiVersion": "example.com/v1", "metadata": map[string]any{"name": "widget"}}),
			wantErr: "kind",
		},
		{
			name:    "empty kind",
			spec:    inlineArchiveSpec(map[string]any{"apiVersion": "example.com/v1", "kind": "", "metadata": map[string]any{"name": "widget"}}),
			wantErr: "kind",
		},
		{
			name:    "missing metadata",
			spec:    inlineArchiveSpec(map[string]any{"apiVersion": "example.com/v1", "kind": "Widget"}),
			wantErr: "metadata",
		},
		{
			name:    "missing name",
			spec:    inlineArchiveSpec(map[string]any{"apiVersion": "example.com/v1", "kind": "Widget", "metadata": map[string]any{}}),
			wantErr: "metadata.name",
		},
		{
			name:    "empty name",
			spec:    inlineArchiveSpec(archiveManifest("")),
			wantErr: "metadata.name",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := newArchive(tc.spec)
			err := c.Create(t.Context(), archive)
			if tc.wantErr != "" {
				require.True(t, apierrors.IsInvalid(err), "expected invalid create, got %v", err)
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			stored := newArchive(nil)
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(archive), stored))
			require.Equal(t, tc.spec, stored.Object["spec"])
		})
	}
}

func TestClusterObjectArchiveUpdateValidation(t *testing.T) {
	c := newClient(t)
	for _, tc := range []struct {
		name    string
		initial []any
		update  func(*unstructured.Unstructured)
		wantErr string
	}{
		{
			name:    "archive metadata can change",
			initial: archiveManifests(1),
			update:  func(archive *unstructured.Unstructured) { archive.SetLabels(map[string]string{"updated": "true"}) },
		},
		{
			name:    "cannot add manifests",
			initial: archiveManifests(1),
			update: func(archive *unstructured.Unstructured) {
				archive.Object["spec"] = inlineArchiveSpec(archiveManifests(2)...)
			},
			wantErr: "spec is immutable",
		},
		{
			name:    "cannot remove manifests",
			initial: archiveManifests(2),
			update: func(archive *unstructured.Unstructured) {
				archive.Object["spec"] = inlineArchiveSpec(archiveManifests(1)...)
			},
			wantErr: "spec is immutable",
		},
		{
			name:    "cannot reorder manifests",
			initial: []any{archiveManifest("first"), archiveManifest("second")},
			update: func(archive *unstructured.Unstructured) {
				archive.Object["spec"] = inlineArchiveSpec(archiveManifest("second"), archiveManifest("first"))
			},
			wantErr: "spec is immutable",
		},
		{
			name:    "cannot modify unknown nested manifest fields",
			initial: []any{archiveManifest("widget")},
			update: func(archive *unstructured.Unstructured) {
				manifest := archiveManifest("widget")
				manifest["spec"] = map[string]any{"settings": map[string]any{"color": "red"}}
				archive.Object["spec"] = inlineArchiveSpec(manifest)
			},
			wantErr: "spec is immutable",
		},
		{
			name:    "cannot replace an unknown nested manifest key",
			initial: []any{archiveManifest("widget")},
			update: func(archive *unstructured.Unstructured) {
				manifest := archiveManifest("widget")
				manifest["spec"] = map[string]any{"settings": map[string]any{"colour": "red"}}
				archive.Object["spec"] = inlineArchiveSpec(manifest)
			},
			wantErr: "spec is immutable",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := newArchive(inlineArchiveSpec(tc.initial...))
			require.NoError(t, c.Create(t.Context(), archive))
			tc.update(archive)
			err := c.Update(t.Context(), archive)
			if tc.wantErr != "" {
				require.True(t, apierrors.IsInvalid(err), "expected invalid update, got %v", err)
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}
