package controllers

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"github.com/blang/semver/v4"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/operator-framework/operator-registry/v2/alpha/declcfg"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
	"github.com/operator-framework/operator-controller/internal/operator-controller/resolve"
	imageutil "github.com/operator-framework/operator-controller/internal/shared/util/image"
)

// TestSource is an in-memory policy, not a production API source. It provides
// no deprecation evidence: sources without deprecation data are reported
// exactly like sources whose evaluation found none. It implements the
// optional BundleSourceChangePolicy, returning enqueue, so tests can
// exercise event routing.
type TestSource struct {
	result   *RevisionMetadata
	err      error
	maintain bool
	enqueue  bool
}

func (s *TestSource) Resolve(context.Context, *ocv1.ClusterExtension, *ocv1.BundleMetadata) (*RevisionMetadata, error) {
	return s.result, s.err
}

func (s *TestSource) RecoverFromResolutionError(_ context.Context, _ *ocv1.ClusterExtension, _ *RevisionStates, resolveErr error) (*RevisionMetadata, error) {
	return nil, resolveErr
}

func (s *TestSource) ReconcileOnBundleSourceChange(*ocv1.ClusterExtension, client.Object) bool {
	return s.enqueue
}

func (s *TestSource) CanMaintainWithoutContent(*ocv1.ClusterExtension, *RevisionStates, *RevisionMetadata) bool {
	return s.maintain
}

// staticSource adapts a prebuilt source to the per-reconcile constructor
// registry.
func staticSource(s BundleSource) func(*ocv1.ClusterExtension) (BundleSource, error) {
	return func(*ocv1.ClusterExtension) (BundleSource, error) { return s, nil }
}

// catalogSource wires the real catalog constructor into the registry.
func catalogSource(r resolve.Resolver, c client.Client) func(*ocv1.ClusterExtension) (BundleSource, error) {
	return func(ext *ocv1.ClusterExtension) (BundleSource, error) {
		return NewCatalogSource(ext.Spec.Source.Catalog, r, c)
	}
}

// mandatoryOnlySource implements only the mandatory BundleSource contract,
// so catalog events must not enqueue its extensions.
type mandatoryOnlySource struct{}

func (mandatoryOnlySource) Resolve(context.Context, *ocv1.ClusterExtension, *ocv1.BundleMetadata) (*RevisionMetadata, error) {
	return nil, nil
}

func (mandatoryOnlySource) RecoverFromResolutionError(_ context.Context, _ *ocv1.ClusterExtension, _ *RevisionStates, resolveErr error) (*RevisionMetadata, error) {
	return nil, resolveErr
}

func (mandatoryOnlySource) CanMaintainWithoutContent(*ocv1.ClusterExtension, *RevisionStates, *RevisionMetadata) bool {
	return false
}

// deprecatingResolver is a resolver fake that also provides deprecation
// evidence, standing in for *resolve.CatalogResolver.
type deprecatingResolver struct {
	resolve.Func
	deprecation *declcfg.Deprecation
	queryErr    error
}

func (r deprecatingResolver) GetDeprecations(context.Context, *ocv1.ClusterExtension) (*declcfg.Deprecation, error) {
	return r.deprecation, r.queryErr
}

type forbiddenCatalogClient struct{ client.Client }

func (*forbiddenCatalogClient) List(context.Context, client.ObjectList, ...client.ListOption) error {
	panic("source isolation violated: catalog client used")
}

type successfulSourceApplier struct{}

func (successfulSourceApplier) Apply(context.Context, fs.FS, *ocv1.ClusterExtension, map[string]string, map[string]string) (bool, string, error) {
	return true, "", nil
}

func sourceExtension(sourceType string) *ocv1.ClusterExtension {
	ext := &ocv1.ClusterExtension{Spec: ocv1.ClusterExtensionSpec{Source: ocv1.SourceConfig{
		SourceType: sourceType,
	}}}
	if sourceType == ocv1.SourceTypeCatalog {
		ext.Spec.Source.Catalog = &ocv1.CatalogFilter{PackageName: "example"}
	}
	return ext
}

func sourceRevision(name, version string) *RevisionMetadata {
	return &RevisionMetadata{Package: "example", Image: "example/bundle:latest", BundleMetadata: ocv1.BundleMetadata{Name: name, Version: version}}
}

func forbiddenCatalogResolver(context.Context, *ocv1.ClusterExtension, *ocv1.BundleMetadata) (*declcfg.Bundle, *declcfg.VersionRelease, error) {
	panic("source isolation violated: catalog resolver used")
}

// TestSourceWithoutDeprecationDataManifestsAsNotDeprecated covers the contract
// for sources that implement none of the deprecation interfaces: absence of
// the capability manifests exactly like an evaluation that found no
// deprecations, on success and on resolution failure alike.
func TestSourceWithoutDeprecationDataManifestsAsNotDeprecated(t *testing.T) {
	resolutionErr := errors.New("test source failed")
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "success"},
		{name: "resolution error", err: resolutionErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installed := sourceRevision("old", "1.0.0")
			state := &reconcileState{revisionStates: &RevisionStates{Installed: installed}}
			source := &TestSource{result: sourceRevision("selected", "2.0.0"), err: tc.err}
			ext := sourceExtension("TestSource")
			_, err := ResolveBundle(BundleSources{"TestSource": staticSource(source)})(t.Context(), state, ext)
			require.ErrorIs(t, err, tc.err)
			for _, condType := range []string{ocv1.ClusterExtensionTypeDeprecated, ocv1.ClusterExtensionTypePackageDeprecated, ocv1.ClusterExtensionTypeChannelDeprecated, ocv1.ClusterExtensionTypeBundleDeprecated} {
				condition := apimeta.FindStatusCondition(ext.Status.Conditions, condType)
				require.NotNil(t, condition)
				require.Equal(t, metav1.ConditionFalse, condition.Status)
				require.Equal(t, ocv1.ClusterExtensionReasonNotDeprecated, condition.Reason)
			}
		})
	}
}

func TestSourceSelectionOwnsResolution(t *testing.T) {
	resolutionErr := errors.New("test source failed")
	for _, rolling := range []bool{false, true} {
		for _, sourceErr := range []error{nil, resolutionErr, reconcile.TerminalError(resolutionErr)} {
			t.Run(testingName(rolling, sourceErr), func(t *testing.T) {
				installed := sourceRevision("old", "1.0.0")
				target := sourceRevision("selected", "2.0.0")
				rollingRevision := sourceRevision("rolling", "1.1.0")
				state := &reconcileState{revisionStates: &RevisionStates{Installed: installed}}
				if rolling {
					state.revisionStates.RollingOut = []*RevisionMetadata{rollingRevision}
				}
				source := &TestSource{result: target, err: sourceErr}
				sources := BundleSources{
					"TestSource":           staticSource(source),
					ocv1.SourceTypeCatalog: catalogSource(resolve.Func(forbiddenCatalogResolver), &forbiddenCatalogClient{}),
				}
				ext := sourceExtension("TestSource")
				_, err := ResolveBundle(sources)(t.Context(), state, ext)
				if rolling {
					// Rollout continuation is selected without consulting resolution.
					require.NoError(t, err)
					require.Same(t, rollingRevision, state.resolvedRevisionMetadata)
					return
				}
				require.ErrorIs(t, err, sourceErr)
				if sourceErr != nil {
					require.Nil(t, state.resolvedRevisionMetadata)
					require.Equal(t, installed.BundleMetadata, ext.Status.Install.Bundle)
					return
				}
				require.Same(t, target, state.resolvedRevisionMetadata)
				_, err = ApplyBundle(successfulSourceApplier{})(t.Context(), state, ext)
				require.NoError(t, err)
			})
		}
	}
}

func testingName(rolling bool, err error) string {
	name := "fresh"
	if rolling {
		name = "rolling"
	}
	if err != nil {
		name += "/" + err.Error()
	}
	return name
}

func TestSourceLookupRejectsUnknownAndNilBeforeRollout(t *testing.T) {
	for _, sourceType := range []string{"Unknown", "Nil"} {
		for _, rolling := range []bool{false, true} {
			t.Run(sourceType+"/"+testingName(rolling, nil), func(t *testing.T) {
				sources := BundleSources{
					"Nil":                  nil,
					ocv1.SourceTypeCatalog: catalogSource(resolve.Func(forbiddenCatalogResolver), &forbiddenCatalogClient{}),
				}
				state := &reconcileState{revisionStates: &RevisionStates{}}
				if rolling {
					state.revisionStates.RollingOut = []*RevisionMetadata{sourceRevision("rolling", "1.0.0")}
				}
				_, err := ResolveBundle(sources)(t.Context(), state, sourceExtension(sourceType))
				require.ErrorContains(t, err, "unsupported sourceType "+`"`+sourceType+`"`)
				require.Nil(t, state.resolvedRevisionMetadata)
			})
		}
	}
}

func TestCatalogSourcePreservesFirstRollingRevision(t *testing.T) {
	first, last := sourceRevision("first", "1.0.0"), sourceRevision("last", "2.0.0")
	state := &reconcileState{revisionStates: &RevisionStates{RollingOut: []*RevisionMetadata{first, last}}}
	ext := sourceExtension(ocv1.SourceTypeCatalog)
	sources := BundleSources{ocv1.SourceTypeCatalog: catalogSource(resolve.Func(forbiddenCatalogResolver), &forbiddenCatalogClient{})}
	_, err := ResolveBundle(sources)(t.Context(), state, ext)
	require.NoError(t, err)
	require.Same(t, first, state.resolvedRevisionMetadata)
}

// TestDeprecationEvidenceCollectedDuringRollout covers deprecation evidence
// collection while a rollout is in progress: resolution is not consulted
// (the resolver panics if called), and evidence still populates conditions.
func TestDeprecationEvidenceCollectedDuringRollout(t *testing.T) {
	deprecation := &declcfg.Deprecation{Entries: []declcfg.DeprecationEntry{{
		Reference: declcfg.PackageScopedReference{Schema: declcfg.SchemaPackage, Name: "example"}, Message: "deprecated package",
	}}}
	rolling := sourceRevision("rolling", "1.1.0")
	state := &reconcileState{revisionStates: &RevisionStates{RollingOut: []*RevisionMetadata{rolling}}}
	ext := sourceExtension(ocv1.SourceTypeCatalog)
	r := deprecatingResolver{
		Func:        resolve.Func(forbiddenCatalogResolver),
		deprecation: deprecation,
	}
	_, err := ResolveBundle(BundleSources{ocv1.SourceTypeCatalog: catalogSource(r, &forbiddenCatalogClient{})})(t.Context(), state, ext)
	require.NoError(t, err)
	require.Same(t, rolling, state.resolvedRevisionMetadata)
	condition := apimeta.FindStatusCondition(ext.Status.Conditions, ocv1.ClusterExtensionTypePackageDeprecated)
	require.Equal(t, metav1.ConditionTrue, condition.Status)
	require.Equal(t, "deprecated package", condition.Message)
}

func TestCatalogPolicyRequiresCatalogConfiguration(t *testing.T) {
	ext := sourceExtension(ocv1.SourceTypeCatalog)
	ext.Spec.Source.Catalog = nil
	sources := BundleSources{ocv1.SourceTypeCatalog: catalogSource(resolve.Func(forbiddenCatalogResolver), &forbiddenCatalogClient{})}
	for _, rolling := range []bool{false, true} {
		t.Run(testingName(rolling, nil), func(t *testing.T) {
			state := &reconcileState{revisionStates: &RevisionStates{}}
			if rolling {
				state.revisionStates.RollingOut = []*RevisionMetadata{sourceRevision("rolling", "1.0.0")}
			}
			_, err := ResolveBundle(sources)(t.Context(), state, ext)
			require.ErrorContains(t, err, "catalog source requires spec.source.catalog")
			require.Nil(t, state.resolvedRevisionMetadata)
		})
	}
}

// countingDeprecationResolver counts deprecation fetches.
type countingDeprecationResolver struct {
	Func        resolve.Func
	deprecation *declcfg.Deprecation
	err         error
	fetches     int
}

func (r *countingDeprecationResolver) Resolve(ctx context.Context, ext *ocv1.ClusterExtension, installed *ocv1.BundleMetadata) (*declcfg.Bundle, *declcfg.VersionRelease, error) {
	return r.Func(ctx, ext, installed)
}

func (r *countingDeprecationResolver) GetDeprecations(context.Context, *ocv1.ClusterExtension) (*declcfg.Deprecation, error) {
	r.fetches++
	return r.deprecation, r.err
}

// TestDeprecationEvidenceFetchedOnceAndReprojected covers the per-reconcile
// evidence lifecycle: ResolveBundle collects the evidence once, and the
// post-rollout refresh in ApplyBundle re-projects the stored evidence for
// the newly installed bundle without fetching again.
func TestDeprecationEvidenceFetchedOnceAndReprojected(t *testing.T) {
	deprecation := &declcfg.Deprecation{Entries: []declcfg.DeprecationEntry{{
		Reference: declcfg.PackageScopedReference{Schema: declcfg.SchemaPackage, Name: "example"}, Message: "deprecated package",
	}}}
	r := &countingDeprecationResolver{
		Func: resolve.Func(func(context.Context, *ocv1.ClusterExtension, *ocv1.BundleMetadata) (*declcfg.Bundle, *declcfg.VersionRelease, error) {
			return &declcfg.Bundle{Name: "example.v1", Package: "example", Image: "example/bundle:v1"}, &declcfg.VersionRelease{Version: semver.MustParse("1.0.0")}, nil
		}),
		deprecation: deprecation,
	}
	state := &reconcileState{revisionStates: &RevisionStates{}}
	ext := sourceExtension(ocv1.SourceTypeCatalog)
	sources := BundleSources{ocv1.SourceTypeCatalog: catalogSource(r, &forbiddenCatalogClient{})}

	_, err := ResolveBundle(sources)(t.Context(), state, ext)
	require.NoError(t, err)
	require.Equal(t, 1, r.fetches)
	require.Equal(t, metav1.ConditionTrue, apimeta.FindStatusCondition(ext.Status.Conditions, ocv1.ClusterExtensionTypePackageDeprecated).Status)
	// Nothing is installed yet, so the bundle condition is Absent.
	require.Equal(t, metav1.ConditionUnknown, apimeta.FindStatusCondition(ext.Status.Conditions, ocv1.ClusterExtensionTypeBundleDeprecated).Status)

	_, err = ApplyBundle(successfulSourceApplier{})(t.Context(), state, ext)
	require.NoError(t, err)
	// The refresh re-projects the stored evidence; no second fetch.
	require.Equal(t, 1, r.fetches)
	require.NotNil(t, state.revisionStates.Installed)
}

// TestDeprecationEvidenceUnknownOnFailedQuery covers a capable source whose
// query fails: the evidence is unknown.
func TestDeprecationEvidenceUnknownOnFailedQuery(t *testing.T) {
	r := &countingDeprecationResolver{
		Func: resolve.Func(func(context.Context, *ocv1.ClusterExtension, *ocv1.BundleMetadata) (*declcfg.Bundle, *declcfg.VersionRelease, error) {
			return &declcfg.Bundle{Name: "example.v1", Package: "example", Image: "example/bundle:v1"}, &declcfg.VersionRelease{Version: semver.MustParse("1.0.0")}, nil
		}),
		err: errors.New("catalog data unavailable"),
	}
	state := &reconcileState{revisionStates: &RevisionStates{}}
	ext := sourceExtension(ocv1.SourceTypeCatalog)
	sources := BundleSources{ocv1.SourceTypeCatalog: catalogSource(r, &forbiddenCatalogClient{})}

	_, err := ResolveBundle(sources)(t.Context(), state, ext)
	require.NoError(t, err)
	require.Equal(t, 1, r.fetches)
	require.Equal(t, metav1.ConditionUnknown, apimeta.FindStatusCondition(ext.Status.Conditions, ocv1.ClusterExtensionTypePackageDeprecated).Status)
}

func TestCatalogSourceDeprecationEvidence(t *testing.T) {
	resolutionErr := errors.New("catalog resolution failed")
	deprecation := &declcfg.Deprecation{Entries: []declcfg.DeprecationEntry{{
		Reference: declcfg.PackageScopedReference{Schema: declcfg.SchemaPackage, Name: "example"}, Message: "deprecated package",
	}}}
	for _, tc := range []struct {
		name        string
		err         error
		deprecation *declcfg.Deprecation
		queryErr    error
		status      metav1.ConditionStatus
	}{
		{name: "success empty", status: metav1.ConditionFalse},
		{name: "error without evidence", err: resolutionErr, queryErr: errors.New("catalog data unavailable"), status: metav1.ConditionUnknown},
		{name: "error with evidence", err: resolutionErr, deprecation: deprecation, status: metav1.ConditionTrue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := sourceExtension(ocv1.SourceTypeCatalog)
			state := &reconcileState{revisionStates: &RevisionStates{}}
			r := deprecatingResolver{
				Func: resolve.Func(func(context.Context, *ocv1.ClusterExtension, *ocv1.BundleMetadata) (*declcfg.Bundle, *declcfg.VersionRelease, error) {
					return &declcfg.Bundle{Name: "example.v1", Package: "example", Image: "example/bundle:v1"}, &declcfg.VersionRelease{Version: semver.MustParse("1.0.0")}, tc.err
				}),
				deprecation: tc.deprecation,
				queryErr:    tc.queryErr,
			}
			_, err := ResolveBundle(BundleSources{ocv1.SourceTypeCatalog: catalogSource(r, &forbiddenCatalogClient{})})(t.Context(), state, ext)
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.status, apimeta.FindStatusCondition(ext.Status.Conditions, ocv1.ClusterExtensionTypePackageDeprecated).Status)
		})
	}
}

func TestCatalogSourceFallbackPreservesVersionStringPolicy(t *testing.T) {
	sch := runtime.NewScheme()
	require.NoError(t, ocv1.AddToScheme(sch))
	resolutionErr := errors.New("catalog unavailable")
	for _, version := range []string{"", "1.0.0", ">=1.0.0"} {
		for _, catalogExists := range []bool{false, true} {
			t.Run(version+"/"+testingName(catalogExists, nil), func(t *testing.T) {
				builder := fake.NewClientBuilder().WithScheme(sch)
				if catalogExists {
					builder.WithObjects(&ocv1.ClusterCatalog{ObjectMeta: metav1.ObjectMeta{Name: "catalog"}})
				}
				ext := sourceExtension(ocv1.SourceTypeCatalog)
				ext.Spec.Source.Catalog = &ocv1.CatalogFilter{PackageName: "example", Version: version}
				installed := sourceRevision("installed", "1.0.0")
				state := &reconcileState{revisionStates: &RevisionStates{Installed: installed}}
				r := resolve.Func(func(context.Context, *ocv1.ClusterExtension, *ocv1.BundleMetadata) (*declcfg.Bundle, *declcfg.VersionRelease, error) {
					return nil, nil, resolutionErr
				})
				_, err := ResolveBundle(BundleSources{ocv1.SourceTypeCatalog: catalogSource(r, builder.Build())})(t.Context(), state, ext)
				if catalogExists || version == ">=1.0.0" {
					require.ErrorIs(t, err, resolutionErr)
					require.Nil(t, state.resolvedRevisionMetadata)
				} else {
					require.NoError(t, err)
					require.Same(t, installed, state.resolvedRevisionMetadata)
				}
			})
		}
	}
}

func TestUnpackUsesSelectedSourceMaintenancePolicy(t *testing.T) {
	pullErr := errors.New("content unavailable")
	installed := sourceRevision("same", "1.0.0")
	target := sourceRevision("same", "1.0.0")
	target.Image, target.Package = "changed/image:v1", "changed-package"
	for _, tc := range []struct {
		name       string
		sourceType string
		source     func(*ocv1.ClusterExtension) (BundleSource, error)
		wantError  bool
	}{
		{name: "catalog legacy name version", sourceType: ocv1.SourceTypeCatalog, source: catalogSource(resolve.Func(forbiddenCatalogResolver), &forbiddenCatalogClient{})},
		{name: "test rejects maintenance", sourceType: "TestSource", source: staticSource(&TestSource{result: target}), wantError: true},
		{name: "test permits maintenance", sourceType: "TestSource", source: staticSource(&TestSource{result: target, maintain: true})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &reconcileState{
				revisionStates: &RevisionStates{Installed: installed, RollingOut: []*RevisionMetadata{target}},
			}
			ext := sourceExtension(tc.sourceType)
			_, err := ResolveBundle(BundleSources{tc.sourceType: tc.source})(t.Context(), state, ext)
			require.NoError(t, err)
			_, err = UnpackBundle(&imageutil.FakePuller{Error: pullErr}, nil)(t.Context(), state, ext)
			if tc.wantError {
				require.ErrorIs(t, err, pullErr)
			} else {
				require.NoError(t, err)
				require.Nil(t, state.imageFS)
			}
		})
	}
}

func TestCatalogEventUsesSourcePolicy(t *testing.T) {
	sch := runtime.NewScheme()
	require.NoError(t, ocv1.AddToScheme(sch))
	objects := make([]client.Object, 0, 6)
	for _, name := range []string{ocv1.SourceTypeCatalog, "TestSource", "InterestedTestSource", "MandatoryOnly", "Unknown", "Nil"} {
		ext := sourceExtension(name)
		ext.Name = name
		objects = append(objects, ext)
	}
	c := fake.NewClientBuilder().WithScheme(sch).WithObjects(objects...).Build()
	sources := BundleSources{
		ocv1.SourceTypeCatalog: catalogSource(nil, &forbiddenCatalogClient{}),
		"TestSource":           staticSource(&TestSource{}),
		"InterestedTestSource": staticSource(&TestSource{enqueue: true}),
		"MandatoryOnly":        staticSource(mandatoryOnlySource{}),
		"Nil":                  nil,
	}
	requests := clusterExtensionRequestsForCatalog(c, logr.Discard(), sources)(t.Context(), &ocv1.ClusterCatalog{})
	names := make([]string, 0, len(requests))
	for _, request := range requests {
		names = append(names, request.Name)
	}
	require.ElementsMatch(t, []string{ocv1.SourceTypeCatalog, "InterestedTestSource"}, names)
	_, err := sources.For(sourceExtension("TestSource"))
	require.NoError(t, err)
}

func TestCatalogEventPredicatePreservesResolvedRefBehavior(t *testing.T) {
	catalog := &ocv1.ClusterCatalog{Status: ocv1.ClusterCatalogStatus{ResolvedSource: &ocv1.ResolvedCatalogSource{
		Image: &ocv1.ResolvedImageSource{Ref: "example/catalog@sha256:old"},
	}}}
	updated := catalog.DeepCopy()
	updated.Labels = map[string]string{"changed": "label"}
	require.False(t, catalogResolutionInputsChanged(event.UpdateEvent{ObjectOld: catalog, ObjectNew: updated}))
	updated.Status.ResolvedSource.Image.Ref = "example/catalog@sha256:new"
	require.True(t, catalogResolutionInputsChanged(event.UpdateEvent{ObjectOld: catalog, ObjectNew: updated}))
	require.True(t, catalogResolutionInputsChanged(event.UpdateEvent{ObjectOld: &ocv1.ClusterCatalog{}, ObjectNew: updated}))
}
