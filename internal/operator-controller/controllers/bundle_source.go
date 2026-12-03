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

	"sigs.k8s.io/controller-runtime/pkg/client"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
)

// BundleSource is the mandatory behavior of an object that can resolve a
// bundle from a source. A BundleSource is constructed once per reconcile
// from the extension's spec.source payload (see BundleSources);
// construction validates the payload, so its methods may rely on it for
// the rest of the reconcile.
//
// The shared reconciliation steps own engagement policy: Resolve is called
// only at steady state with no rollout in progress, RecoverFromResolutionError
// is invoked only when Resolve fails, and CanMaintainWithoutContent is
// consulted only when bundle content cannot be pulled. Implementations must
// not hide preconditions or fallbacks inside Resolve.
//
// Deprecation evidence and bundle source event routing are deliberately not
// part of this contract: see resolve.DeprecationSource and
// BundleSourceChangePolicy.
type BundleSource interface {
	// Resolve selects the bundle to install or upgrade to. It is called only
	// at steady state, with no rollout in progress.
	Resolve(ctx context.Context, ext *ocv1.ClusterExtension, installedBundle *ocv1.BundleMetadata) (*RevisionMetadata, error)

	// RecoverFromResolutionError is invoked only when Resolve returned an
	// error. Returning a nil error with a non-nil result authorizes
	// maintaining the installed bundle (see maintainInstalled); returning an
	// error classifies the failure for retry.
	RecoverFromResolutionError(ctx context.Context, ext *ocv1.ClusterExtension, revisions *RevisionStates, resolveErr error) (*RevisionMetadata, error)

	// CanMaintainWithoutContent authorizes maintaining the current
	// installation when bundle content cannot be pulled.
	CanMaintainWithoutContent(ext *ocv1.ClusterExtension, revisions *RevisionStates, resolved *RevisionMetadata) bool
}

// BundleSourceChangePolicy is an optional capability for sources whose
// bundles are served by cluster objects, such as ClusterCatalogs. Sources
// that do not implement it are never enqueued on bundle source changes.
type BundleSourceChangePolicy interface {
	// ReconcileOnBundleSourceChange reports whether a bundle source object
	// change should enqueue a reconcile for the extension.
	ReconcileOnBundleSourceChange(ext *ocv1.ClusterExtension, bundleSource client.Object) bool
}

// BundleSources maps spec.source.sourceType to a bundle source constructor.
type BundleSources map[string]func(ext *ocv1.ClusterExtension) (BundleSource, error)

// For constructs the bundle source for ext's sourceType, or returns an
// error before any source is invoked: no constructor is registered, the
// constructor fails, or the constructor returns nil.
func (sources BundleSources) For(ext *ocv1.ClusterExtension) (BundleSource, error) {
	build := sources[ext.Spec.Source.SourceType]
	if build == nil {
		return nil, fmt.Errorf("unsupported sourceType %q: no bundle source is registered", ext.Spec.Source.SourceType)
	}
	source, err := build(ext)
	if err != nil {
		return nil, err
	}
	if source == nil {
		return nil, fmt.Errorf("sourceType %q: bundle source constructor returned nil", ext.Spec.Source.SourceType)
	}
	return source, nil
}

// maintainInstalled is the general installed-bundle fallback action: it
// targets the installed revision so the shared unpack and apply pipeline
// maintains the existing installation.
func maintainInstalled(revisions *RevisionStates) *RevisionMetadata {
	return revisions.Installed
}
