package resolve

import (
	"context"

	"github.com/operator-framework/operator-registry/v2/alpha/declcfg"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
)

// Resolver selects a bundle from a source. Callers own engagement policy:
// Resolve is called only when the source's preconditions hold (for example,
// no rollout is in progress), and recovery from returned errors happens in
// the caller. Implementations must not build their own fallbacks.
type Resolver interface {
	Resolve(ctx context.Context, ext *ocv1.ClusterExtension, installedBundle *ocv1.BundleMetadata) (*declcfg.Bundle, *declcfg.VersionRelease, error)
}

type Func func(ctx context.Context, ext *ocv1.ClusterExtension, installedBundle *ocv1.BundleMetadata) (*declcfg.Bundle, *declcfg.VersionRelease, error)

func (f Func) Resolve(ctx context.Context, ext *ocv1.ClusterExtension, installedBundle *ocv1.BundleMetadata) (*declcfg.Bundle, *declcfg.VersionRelease, error) {
	return f(ctx, ext, installedBundle)
}

// DeprecationSource is an optional capability: the package's deprecation
// record. The record follows the FBC olm.deprecations schema: one record
// per package whose entries reference the package, a channel, or a bundle,
// each entry carrying its own message. A source that cannot provide
// deprecation data does not implement it; consumers use a type assertion
// and report the absence of the capability exactly like an evaluation
// that found no deprecations. The interface carries evidence only;
// consumers must never use it to decide control flow such as source
// selection, fallback, or maintenance.
type DeprecationSource interface {
	GetDeprecations(ctx context.Context, ext *ocv1.ClusterExtension) (*declcfg.Deprecation, error)
}
