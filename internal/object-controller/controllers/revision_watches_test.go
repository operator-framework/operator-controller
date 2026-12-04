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
	"pkg.package-operator.run/boxcutter/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/structured-merge-diff/v6/typed"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
)

func TestRevisionWatchesRegistersNewPhaseWithoutDroppingExistingWatches(t *testing.T) {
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
	watchErr := errors.New("watch unavailable")
	gomock.InOrder(
		cache.EXPECT().Watch(ctx, owner, sets.New(known)).Return(nil),
		cache.EXPECT().Watch(ctx, owner, sets.New(known, newKind)).Return(watchErr),
		cache.EXPECT().Watch(ctx, owner, sets.New(known, newKind)).Return(nil),
	)

	watches := &revisionWatches{owner: owner, cache: cache}
	require.NoError(t, watches.establish(ctx, mapper, revision))
	require.NoError(t, watches.ensurePhase(ctx, knownPhase))
	require.ErrorIs(t, watches.ensurePhase(ctx, newPhase), watchErr)
	require.NoError(t, watches.ensurePhase(ctx, newPhase))
	require.NoError(t, watches.ensurePhase(ctx, knownPhase))
	require.NoError(t, watches.ensurePhase(ctx, newPhase))
}

type watchTestRESTMapper struct {
	meta.RESTMapper
	mappingErr error
}

func (m watchTestRESTMapper) RESTMapping(schema.GroupKind, ...string) (*meta.RESTMapping, error) {
	return nil, m.mappingErr
}

func TestRevisionWatchesDoesNotDeferMixedDiscoveryFailure(t *testing.T) {
	gvk := schema.GroupVersionKind{Group: "preflight.example.com", Version: "v1", Kind: "DemoWidget"}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	owner := &ocv1.ClusterObjectSet{}
	rev := boxcutter.NewRevision("demo-1", 1, []boxcutter.Phase{boxcutter.NewPhase("new", []client.Object{obj})})
	mapper := watchTestRESTMapper{mappingErr: &apiutil.ErrResourceDiscoveryFailed{
		gvk.GroupVersion():                           &meta.NoResourceMatchError{PartialResource: gvk.GroupVersion().WithResource("demowidgets")},
		{Group: "broken.example.com", Version: "v1"}: context.DeadlineExceeded,
	}}
	watches := &revisionWatches{owner: owner, cache: NewMockTrackingCache(gomock.NewController(t))}
	require.ErrorIs(t, watches.establish(t.Context(), mapper, rev), context.DeadlineExceeded)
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

func TestPhaseValidatorWatchHook(t *testing.T) {
	preflightErr := &validation.PhaseValidationError{PhaseName: "resources", PhaseError: errors.New("validation failed")}
	watchErr := errors.New("watch failed")
	for _, tc := range []struct {
		name         string
		preflightErr error
		watchErr     error
		wantErr      error
		wantCalls    []string
	}{
		{
			name:         "failed preflight is returned without starting watches",
			preflightErr: preflightErr,
			wantErr:      preflightErr,
			wantCalls:    []string{"preflight"},
		},
		{
			name:      "watches are checked after successful validation",
			watchErr:  watchErr,
			wantErr:   watchErr,
			wantCalls: []string{"preflight", "watch"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			phase := boxcutter.NewPhase("resources", nil)
			validator := phaseValidatorWithHook{
				validate: func(context.Context, machinerytypes.Phase, ...machinerytypes.PhaseReconcileOption) error {
					calls = append(calls, "preflight")
					return tc.preflightErr
				},
				after: func(ctx context.Context, got machinerytypes.Phase) error {
					calls = append(calls, "watch")
					require.Equal(t, phase, got)
					return tc.watchErr
				},
			}
			require.ErrorIs(t, validator.Validate(t.Context(), phase), tc.wantErr)
			require.Equal(t, tc.wantCalls, calls)
		})
	}
}
