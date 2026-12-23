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

package controllers

import (
	"context"
	"fmt"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/operator-framework/operator-registry/v2/alpha/declcfg"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
	"github.com/operator-framework/operator-controller/internal/operator-controller/bundleutil"
	"github.com/operator-framework/operator-controller/internal/operator-controller/resolve"
)

// CatalogSource preserves Catalog resolution and lifecycle policies for a
// single ClusterExtension. It is constructed per reconcile from
// spec.source.catalog; NewCatalogSource fails closed when the payload is
// missing, so Config is never nil.
type CatalogSource struct {
	Config  *ocv1.CatalogFilter
	Catalog resolve.Resolver
	Client  client.Client

	// deprecations is Catalog narrowed to its deprecation capability; nil
	// when Catalog lacks it.
	deprecations resolve.DeprecationSource
}

var (
	_ BundleSource              = (*CatalogSource)(nil)
	_ BundleSourceChangePolicy  = (*CatalogSource)(nil)
	_ resolve.DeprecationSource = (*CatalogSource)(nil)
)

// NewCatalogSource constructs the Catalog bundle source for one
// ClusterExtension. It returns an error when the catalog payload is absent.
// The CRD already rejects such objects at admission; this also covers
// persisted objects that predate that validation.
func NewCatalogSource(catalog *ocv1.CatalogFilter, r resolve.Resolver, c client.Client) (*CatalogSource, error) {
	if catalog == nil {
		return nil, fmt.Errorf("catalog source requires spec.source.catalog")
	}
	return &CatalogSource{
		Config:       catalog,
		Catalog:      r,
		deprecations: deprecationSource(r),
		Client:       c,
	}, nil
}

func deprecationSource(r resolve.Resolver) resolve.DeprecationSource {
	if ds, ok := r.(resolve.DeprecationSource); ok {
		return ds
	}
	return nil
}

// Resolve selects a Catalog bundle for the extension.
func (s *CatalogSource) Resolve(ctx context.Context, ext *ocv1.ClusterExtension, installedBundle *ocv1.BundleMetadata) (*RevisionMetadata, error) {
	log.FromContext(ctx).V(1).Info("resolving bundle")
	bundle, version, err := s.Catalog.Resolve(ctx, ext, installedBundle)
	if err != nil {
		return nil, err
	}
	return &RevisionMetadata{
		Package: bundle.Package,
		Image:   bundle.Image,
		// Preserve MetadataFor's feature-gated version/release normalization.
		BundleMetadata: bundleutil.MetadataFor(bundle.Name, *version),
	}, nil
}

// RecoverFromResolutionError owns recovery when Catalog resolution fails.
//
// Decision logic (evaluated in order):
//  1. No installed bundle → Retry (cannot proceed without any bundle)
//  2. Version change requested → Retry (cannot upgrade without catalog)
//  3. Cannot check catalog existence → Retry (API error, cannot safely decide)
//  4. Catalogs exist → Retry (transient error, catalog may be updating)
//  5. Catalogs deleted → Fallback to installed bundle (maintain current state)
//
// When falling back (case 5), we return the installed bundle and no error,
// allowing the Apply step to run and maintain resources using the existing
// installation. The controller watches ClusterCatalog resources, so
// reconciliation will automatically resume when catalogs return, enabling
// upgrades.
func (s *CatalogSource) RecoverFromResolutionError(ctx context.Context, ext *ocv1.ClusterExtension, revisions *RevisionStates, resolveErr error) (*RevisionMetadata, error) {
	l := log.FromContext(ctx)

	// No installed bundle and resolution failed - cannot proceed
	if revisions.Installed == nil {
		msg := fmt.Sprintf("failed to resolve bundle: %v", resolveErr)
		setStatusProgressing(ext, resolveErr)
		setInstalledStatusFromRevisionStates(ext, revisions)
		ensureFailureConditionsWithReason(ext, ocv1.ClusterExtensionReasonRetrying, msg)
		return nil, resolveErr
	}

	// Check if the spec is requesting a specific version that differs from installed
	specVersion := s.Config.Version
	installedVersion := revisions.Installed.Version

	// If spec requests a different version, we cannot fall back - must fail and retry
	if specVersion != "" && specVersion != installedVersion {
		msg := fmt.Sprintf("unable to upgrade to version %s: %v (currently installed: %s)", specVersion, resolveErr, installedVersion)
		l.Error(resolveErr, "resolution failed and spec requests version change - cannot fall back",
			"requestedVersion", specVersion,
			"installedVersion", installedVersion)
		setStatusProgressing(ext, resolveErr)
		setInstalledStatusFromRevisionStates(ext, revisions)
		ensureFailureConditionsWithReason(ext, ocv1.ClusterExtensionReasonRetrying, msg)
		return nil, resolveErr
	}

	// No version change requested - check if ClusterCatalogs exist
	// Only fall back if ClusterCatalogs have been deleted
	catalogsExist, catalogCheckErr := s.CheckCatalogsExist(ctx)
	if catalogCheckErr != nil {
		msg := fmt.Sprintf("failed to resolve bundle: %v", resolveErr)
		catalogName := getCatalogNameFromSelector(s.Config.Selector)
		l.Error(catalogCheckErr, "error checking if ClusterCatalogs exist, will retry resolution",
			"resolutionError", resolveErr,
			"packageName", s.Config.PackageName,
			"catalogName", catalogName)
		setStatusProgressing(ext, resolveErr)
		setInstalledStatusFromRevisionStates(ext, revisions)
		ensureFailureConditionsWithReason(ext, ocv1.ClusterExtensionReasonRetrying, msg)
		return nil, resolveErr
	}

	if catalogsExist {
		// ClusterCatalogs exist but resolution failed - likely a transient issue (ClusterCatalog updating, cache stale, etc.)
		// Retry resolution instead of falling back
		msg := fmt.Sprintf("failed to resolve bundle, retrying: %v", resolveErr)
		catalogName := getCatalogNameFromSelector(s.Config.Selector)
		l.Error(resolveErr, "resolution failed but matching ClusterCatalogs exist - retrying instead of falling back",
			"packageName", s.Config.PackageName,
			"catalogName", catalogName)
		setStatusProgressing(ext, resolveErr)
		setInstalledStatusFromRevisionStates(ext, revisions)
		ensureFailureConditionsWithReason(ext, ocv1.ClusterExtensionReasonRetrying, msg)
		return nil, resolveErr
	}

	// ClusterCatalogs don't exist (deleted) - fall back to installed bundle to maintain current state.
	// The controller watches ClusterCatalog resources, so when ClusterCatalogs become available again,
	// a reconcile will be triggered automatically, allowing the extension to upgrade.
	catalogName := getCatalogNameFromSelector(s.Config.Selector)
	l.Info("matching ClusterCatalogs unavailable or deleted - falling back to installed bundle to maintain workload",
		"resolutionError", resolveErr.Error(),
		"packageName", s.Config.PackageName,
		"catalogName", catalogName,
		"installedBundle", revisions.Installed.Name,
		"installedVersion", revisions.Installed.Version)
	// Set installed status based on current revision states (needed before Apply runs)
	setInstalledStatusFromRevisionStates(ext, revisions)
	// Return the installed bundle so the Apply step runs and maintains resources.
	// Apply will set Progressing=Succeeded when it completes successfully.
	return maintainInstalled(revisions), nil
}

// GetDeprecations returns catalog deprecation evidence for the desired
// package. CatalogSource requires a resolver that provides deprecations;
// production wiring always uses *resolve.CatalogResolver.
func (s *CatalogSource) GetDeprecations(ctx context.Context, ext *ocv1.ClusterExtension) (*declcfg.Deprecation, error) {
	if s.deprecations == nil {
		return nil, fmt.Errorf("catalog source requires a resolver that provides deprecations (got %T)", s.Catalog)
	}
	return s.deprecations.GetDeprecations(ctx, ext)
}

// ReconcileOnBundleSourceChange preserves the existing fan-out to Catalog
// extensions: catalog sources reconcile on ClusterCatalog changes only.
func (s *CatalogSource) ReconcileOnBundleSourceChange(_ *ocv1.ClusterExtension, bundleSource client.Object) bool {
	_, ok := bundleSource.(*ocv1.ClusterCatalog)
	return ok
}

// CanMaintainWithoutContent preserves the original name/version comparison.
func (s *CatalogSource) CanMaintainWithoutContent(_ *ocv1.ClusterExtension, revisions *RevisionStates, resolved *RevisionMetadata) bool {
	return revisions != nil && revisions.Installed != nil && resolved != nil &&
		resolved.Name == revisions.Installed.Name &&
		resolved.Version == revisions.Installed.Version
}

// getCatalogNameFromSelector extracts the catalog name from the selector if available.
// Returns empty string if selector is nil or doesn't contain the metadata.name label.
func getCatalogNameFromSelector(selector *metav1.LabelSelector) string {
	if selector == nil || selector.MatchLabels == nil {
		return ""
	}
	return selector.MatchLabels["olm.operatorframework.io/metadata.name"]
}

// CheckCatalogsExist checks if any ClusterCatalogs matching Config's
// selector exist. Returns true if at least one matching ClusterCatalog
// exists, false if none exist. Treats a missing ClusterCatalog kind as "no
// ClusterCatalogs exist" (returns false, nil). Returns an error only if
// the check itself fails unexpectedly.
func (s *CatalogSource) CheckCatalogsExist(ctx context.Context) (bool, error) {
	var catalogList *ocv1.ClusterCatalogList
	var listErr error

	if s.Config.Selector == nil {
		// No selector means all ClusterCatalogs match - check if any ClusterCatalogs exist at all
		catalogList = &ocv1.ClusterCatalogList{}
		listErr = s.Client.List(ctx, catalogList, client.Limit(1))
	} else {
		// Convert label selector to k8slabels.Selector
		// Note: An empty LabelSelector matches everything by default
		selector, err := metav1.LabelSelectorAsSelector(s.Config.Selector)
		if err != nil {
			return false, fmt.Errorf("invalid catalog selector: %w", err)
		}

		// List ClusterCatalogs matching the selector (limit to 1 since we only care if any exist)
		catalogList = &ocv1.ClusterCatalogList{}
		listErr = s.Client.List(ctx, catalogList, client.MatchingLabelsSelector{Selector: selector}, client.Limit(1))
	}

	if listErr != nil {
		// Check if the error is because the ClusterCatalog CRD doesn't exist
		// This can happen if catalogd is not installed, which means no ClusterCatalogs exist
		if apimeta.IsNoMatchError(listErr) {
			return false, nil
		}
		return false, fmt.Errorf("failed to list ClusterCatalogs: %w", listErr)
	}

	return len(catalogList.Items) > 0, nil
}
