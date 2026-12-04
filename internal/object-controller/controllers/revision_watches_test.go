package controllers

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/openapi3"
	"pkg.package-operator.run/boxcutter"
	"pkg.package-operator.run/boxcutter/machinery"
	machinerytypes "pkg.package-operator.run/boxcutter/machinery/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/structured-merge-diff/v6/typed"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
)

func TestEstablishWatchIncludesNewlyDiscoveredKinds(t *testing.T) {
	ctx := t.Context()
	owner := &ocv1.ClusterObjectSet{}
	cache := NewMockTrackingCache(gomock.NewController(t))
	known := schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}
	newKind := schema.GroupVersionKind{Group: "preflight.example.com", Version: "v1", Kind: "DemoWidget"}
	knownObject := &unstructured.Unstructured{}
	knownObject.SetGroupVersionKind(known)
	newObject := &unstructured.Unstructured{}
	newObject.SetGroupVersionKind(newKind)
	knownPhase := boxcutter.NewPhase("known", []client.Object{knownObject})
	newPhase := boxcutter.NewPhase("new", []client.Object{newObject})
	revision := boxcutter.NewRevision("demo-1", 1, []boxcutter.Phase{knownPhase, newPhase})
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{known.GroupVersion()})
	mapper.Add(known, meta.RESTScopeNamespace)
	gomock.InOrder(
		cache.EXPECT().Watch(ctx, owner, sets.New(known)).Return(nil),
		cache.EXPECT().Watch(ctx, owner, sets.New(known, newKind)).Return(nil),
	)

	r := &ClusterObjectSetReconciler{Client: fake.NewClientBuilder().WithRESTMapper(mapper).Build(), TrackingCache: cache}
	deferred, err := r.establishWatch(ctx, owner, revision)
	require.NoError(t, err)
	require.True(t, deferred)

	mapper.Add(newKind, meta.RESTScopeRoot)
	deferred, err = r.establishWatch(ctx, owner, revision)
	require.NoError(t, err)
	require.False(t, deferred)
}

type watchTestRESTMapper struct {
	meta.RESTMapper
	mappingErr error
}

func (m watchTestRESTMapper) RESTMapping(schema.GroupKind, ...string) (*meta.RESTMapping, error) {
	return nil, m.mappingErr
}

func TestEstablishWatchDoesNotDeferMixedDiscoveryFailure(t *testing.T) {
	gvk := schema.GroupVersionKind{Group: "preflight.example.com", Version: "v1", Kind: "DemoWidget"}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	owner := &ocv1.ClusterObjectSet{}
	rev := boxcutter.NewRevision("demo-1", 1, []boxcutter.Phase{boxcutter.NewPhase("new", []client.Object{obj})})
	mapper := watchTestRESTMapper{mappingErr: &apiutil.ErrResourceDiscoveryFailed{
		gvk.GroupVersion():                           &meta.NoResourceMatchError{PartialResource: gvk.GroupVersion().WithResource("demowidgets")},
		{Group: "broken.example.com", Version: "v1"}: context.DeadlineExceeded,
	}}
	r := &ClusterObjectSetReconciler{
		Client:        fake.NewClientBuilder().WithRESTMapper(mapper).Build(),
		TrackingCache: NewMockTrackingCache(gomock.NewController(t)),
	}
	_, err := r.establishWatch(t.Context(), owner, rev)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestSchemaRefreshingComparator(t *testing.T) {
	missingSchema := fmt.Errorf("API accessor: %w", &openapi3.GroupVersionNotFoundError{})
	missingKind := fmt.Errorf("desired object: %w", typed.ValidationErrors{{ErrorMessage: "schema error: no type found matching: com.example.preflight.v1.DemoWidget"}})
	invalidField := typed.ValidationErrors{{Path: ".spec", ErrorMessage: "field not declared in schema"}}
	otherErr := errors.New("schema download failed")
	for _, tc := range []struct {
		name         string
		initialErr   error
		freshErr     error
		wantErr      error
		wantRefresh  int
		wantCompares int
	}{
		{name: "missing group version refreshes once", initialErr: missingSchema, wantRefresh: 1, wantCompares: 2},
		{name: "new kind in an existing group version refreshes once", initialErr: missingKind, wantRefresh: 1, wantCompares: 2},
		{name: "ordinary schema violations do not refresh", initialErr: invalidField, wantErr: invalidField, wantCompares: 1},
		{name: "still missing after refresh returns the error", initialErr: missingSchema, freshErr: missingSchema, wantErr: missingSchema, wantRefresh: 1, wantCompares: 2},
		{name: "other errors are not retried", initialErr: otherErr, wantErr: otherErr, wantCompares: 1},
		{name: "successful comparisons use the cached schema", wantCompares: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var refreshes, compares int
			comparator := schemaRefreshingComparator{
				compare: func(machinery.Object, machinery.Object, ...machinerytypes.ComparatorOption) (machinery.CompareResult, error) {
					compares++
					return machinery.CompareResult{}, tc.initialErr
				},
				refresh: func() compareObjects {
					refreshes++
					return func(machinery.Object, machinery.Object, ...machinerytypes.ComparatorOption) (machinery.CompareResult, error) {
						compares++
						return machinery.CompareResult{}, tc.freshErr
					}
				},
			}
			_, err := comparator.Compare(&unstructured.Unstructured{}, &unstructured.Unstructured{})
			if tc.wantErr == nil {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantErr.Error())
			}
			require.Equal(t, tc.wantRefresh, refreshes)
			require.Equal(t, tc.wantCompares, compares)
		})
	}
}
