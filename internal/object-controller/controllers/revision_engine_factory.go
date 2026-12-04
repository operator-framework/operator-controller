//go:build !standard

// This file is excluded from standard builds because ClusterObjectSet
// is an experimental feature. Standard builds use Helm-based applier only.
// The experimental build includes BoxcutterRuntime which requires these factories
// for serviceAccount-scoped client creation and RevisionEngine instantiation.

package controllers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/openapi3"
	"k8s.io/client-go/rest"
	"pkg.package-operator.run/boxcutter/machinery"
	machinerytypes "pkg.package-operator.run/boxcutter/machinery/types"
	"pkg.package-operator.run/boxcutter/managedcache"
	"pkg.package-operator.run/boxcutter/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/structured-merge-diff/v6/typed"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
)

// RevisionEngine defines the interface for reconciling and tearing down revisions.
type RevisionEngine interface {
	Teardown(ctx context.Context, rev machinerytypes.Revision, opts ...machinerytypes.RevisionTeardownOption) (machinery.RevisionTeardownResult, error)
	Reconcile(ctx context.Context, rev machinerytypes.Revision, opts ...machinerytypes.RevisionReconcileOption) (machinery.RevisionResult, error)
}

// RevisionEngineFactory creates a RevisionEngine for a ClusterObjectSet.
type RevisionEngineFactory interface {
	// afterPhaseValidation runs before object reconciliation, only if phase
	// preflight succeeds. It is optional and not used during teardown.
	CreateRevisionEngine(ctx context.Context, rev *ocv1.ClusterObjectSet, afterPhaseValidation func(context.Context, machinerytypes.Phase) error) (RevisionEngine, error)
}

// defaultRevisionEngineFactory creates boxcutter RevisionEngines.
type defaultRevisionEngineFactory struct {
	Scheme          *runtime.Scheme
	TrackingCache   managedcache.TrackingCache
	DiscoveryClient discovery.CachedDiscoveryInterface
	RESTMapper      meta.RESTMapper
	Client          client.Client
}

// CreateRevisionEngine constructs a boxcutter RevisionEngine for the given ClusterObjectSet.
func (f *defaultRevisionEngineFactory) CreateRevisionEngine(ctx context.Context, rev *ocv1.ClusterObjectSet, afterPhaseValidation func(context.Context, machinerytypes.Phase) error) (RevisionEngine, error) {
	fieldOwner := "cos-group/" + rev.Spec.Group
	systemPrefix := ocv1.GroupVersion.Group
	managedBy := ocv1.GroupVersion.Group
	newComparator := func() compareObjects {
		return machinery.NewComparator(f.DiscoveryClient, f.Scheme, fieldOwner).Compare
	}
	return machinery.NewRevisionEngine(
		machinery.NewPhaseEngine(
			machinery.NewObjectEngine(
				f.Scheme, f.TrackingCache, f.Client,
				&schemaRefreshingComparator{
					compare: newComparator(),
					refresh: func() compareObjects {
						discovery.ToCachedDiscoveryInterfaceWithContext(f.DiscoveryClient).InvalidateWithContext(ctx)
						return newComparator()
					},
				},
				fieldOwner, systemPrefix,
				managedBy,
				f.Client,
			),
			phaseValidatorWithHook{
				validate: validation.NewClusterPhaseValidator(f.RESTMapper, f.Client).Validate,
				after:    afterPhaseValidation,
			},
		),
		validation.NewRevisionValidator(), f.Client,
	), nil
}

type compareObjects func(machinery.Object, machinery.Object, ...machinerytypes.ComparatorOption) (machinery.CompareResult, error)

// schemaRefreshingComparator reuses the cached schema until the comparator
// requests a group/version or kind not yet in the cached OpenAPI. An earlier
// phase may have installed that API after the schema was cached.
// Boxcutter captures the OpenAPI client when the comparator is constructed,
// so invalidating discovery alone would still leave this revision's client stale.
type schemaRefreshingComparator struct {
	compare compareObjects
	refresh func() compareObjects
}

func (c *schemaRefreshingComparator) Compare(desired, actual machinery.Object, opts ...machinerytypes.ComparatorOption) (machinery.CompareResult, error) {
	result, err := c.compare(desired, actual, opts...)
	if !isMissingComparisonSchema(err) {
		return result, err
	}
	c.compare = c.refresh()
	return c.compare(desired, actual, opts...)
}

func isMissingComparisonSchema(err error) bool {
	if _, missing := errors.AsType[*openapi3.GroupVersionNotFoundError](err); missing {
		return true
	}
	// A group/version can already exist while the cached schema does not
	// include a newly installed kind. The schema parser reports a missing
	// root type as a ValidationErrors entry without a field path or subtype.
	violations, ok := errors.AsType[typed.ValidationErrors](err)
	return ok && len(violations) == 1 && violations[0].Path == "" &&
		strings.HasPrefix(violations[0].ErrorMessage, "schema error: no type found matching: ")
}

// phaseValidatorWithHook preserves Boxcutter's preflight result and only
// requires the watch to exist once the phase can be reconciled.
type phaseValidatorWithHook struct {
	validate func(context.Context, machinerytypes.Phase, ...machinerytypes.PhaseReconcileOption) error
	after    func(context.Context, machinerytypes.Phase) error
}

func (v phaseValidatorWithHook) Validate(ctx context.Context, phase machinerytypes.Phase, opts ...machinerytypes.PhaseReconcileOption) error {
	if err := v.validate(ctx, phase, opts...); err != nil {
		return err
	}
	if v.after == nil {
		return nil
	}
	return v.after(ctx, phase)
}

// NewDefaultRevisionEngineFactory creates a new defaultRevisionEngineFactory.
func NewDefaultRevisionEngineFactory(
	scheme *runtime.Scheme,
	trackingCache managedcache.TrackingCache,
	discoveryClient discovery.CachedDiscoveryInterface,
	restMapper meta.RESTMapper,
	baseConfig *rest.Config,
) (RevisionEngineFactory, error) {
	if baseConfig == nil {
		return nil, fmt.Errorf("baseConfig is required but not provided")
	}
	c, err := client.New(baseConfig, client.Options{Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("failed to create client: %w", err)
	}
	return &defaultRevisionEngineFactory{
		Scheme:          scheme,
		TrackingCache:   trackingCache,
		DiscoveryClient: discoveryClient,
		RESTMapper:      restMapper,
		Client:          c,
	}, nil
}
