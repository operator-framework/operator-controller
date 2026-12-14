package applier_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
	"github.com/operator-framework/operator-controller/internal/operator-controller/applier"
	"github.com/operator-framework/operator-controller/internal/operator-controller/rukpak/preflights/crdupgradesafety"
	mockapplier "github.com/operator-framework/operator-controller/internal/testutil/mock/applier"
	mockcrdclient "github.com/operator-framework/operator-controller/internal/testutil/mock/crdclient"
)

// crdObjectsConverter renders a single CRD, so that the CRD upgrade safety preflight
// has something to look up through its CRD client whenever it runs.
type crdObjectsConverter struct{}

func (crdObjectsConverter) GetObjectsFromRelease(*release.Release) ([]client.Object, error) {
	crd := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: "widgets.example.com"}}
	crd.SetGroupVersionKind(apiextensionsv1.SchemeGroupVersion.WithKind("CustomResourceDefinition"))
	return []client.Object{crd}, nil
}

func extWithPreflight(preflight *ocv1.PreflightConfig) *ocv1.ClusterExtension {
	ext := testCE.DeepCopy()
	ext.Spec.Install = &ocv1.ClusterExtensionInstallConfig{Preflight: preflight}
	return ext
}

func crdUpgradeSafety(enforcement ocv1.CRDUpgradeSafetyEnforcement) *ocv1.PreflightConfig {
	return &ocv1.PreflightConfig{CRDUpgradeSafety: &ocv1.CRDUpgradeSafetyPreflightConfig{Enforcement: enforcement}}
}

// TestApply_CRDUpgradeSafetyEnforcement verifies, through Apply, that the CRD upgrade safety
// preflight is skipped only when spec.install.preflight.crdUpgradeSafety.enforcement is None,
// and that other preflights are never affected by that setting. The preflight counts as run
// when it looks up the existing CRD through its (mocked) CRD client.
func TestApply_CRDUpgradeSafetyEnforcement(t *testing.T) {
	noInstall := testCE.DeepCopy()

	for _, tc := range []struct {
		name    string
		ext     *ocv1.ClusterExtension
		wantRun bool
	}{
		{name: "enforcement None skips the preflight", ext: extWithPreflight(crdUpgradeSafety(ocv1.CRDUpgradeSafetyEnforcementNone))},
		{name: "enforcement Strict runs the preflight", ext: extWithPreflight(crdUpgradeSafety(ocv1.CRDUpgradeSafetyEnforcementStrict)), wantRun: true},
		{name: "nil install config runs the preflight", ext: noInstall, wantRun: true},
		{name: "nil preflight config runs the preflight", ext: extWithPreflight(nil), wantRun: true},
		{name: "nil crdUpgradeSafety config runs the preflight", ext: extWithPreflight(&ocv1.PreflightConfig{}), wantRun: true},
	} {
		t.Run("helm install, "+tc.name, func(t *testing.T) {
			helmApplier := newPreflightHelm(t, tc.wantRun, &mockActionGetter{
				getClientErr: driver.ErrReleaseNotFound,
				desiredRel:   &release.Release{Info: &release.Info{Status: release.StatusDeployed}, Manifest: validManifest},
			})
			installSucceeded, _, err := helmApplier.Apply(t.Context(), validFS, tc.ext, testObjectLabels, testStorageLabels)
			require.NoError(t, err)
			require.True(t, installSucceeded)
		})

		t.Run("helm upgrade, "+tc.name, func(t *testing.T) {
			helmApplier := newPreflightHelm(t, tc.wantRun, &mockActionGetter{
				currentRel: &release.Release{Info: &release.Info{Status: release.StatusDeployed}},
				desiredRel: &release.Release{Info: &release.Info{Status: release.StatusDeployed}, Manifest: validManifest},
			})
			installSucceeded, _, err := helmApplier.Apply(t.Context(), validFS, tc.ext, testObjectLabels, testStorageLabels)
			require.NoError(t, err)
			require.True(t, installSucceeded)
		})

		t.Run("boxcutter install, "+tc.name, func(t *testing.T) {
			scheme := codTestScheme(t)
			require.NoError(t, apiextensionsv1.AddToScheme(scheme))
			crds, err := crdObjectsConverter{}.GetObjectsFromRelease(nil)
			require.NoError(t, err)

			ctrl := gomock.NewController(t)
			mp := mockapplier.NewMockManifestProvider(ctrl)
			mp.EXPECT().Get(gomock.Any(), gomock.Any()).Return(crds, nil)

			bc := &applier.Boxcutter{
				Client: fake.NewClientBuilder().WithScheme(scheme).Build(),
				Scheme: scheme,
				RevisionGenerator: &applier.SimpleRevisionGenerator{
					Scheme:           scheme,
					ManifestProvider: mp,
					SystemNamespace:  "olmv1-system",
				},
				Preflights:      []applier.Preflight{newCRDUpgradeSafety(ctrl, tc.wantRun)},
				FieldOwner:      "test-owner",
				SystemNamespace: "olmv1-system",
			}
			ext := tc.ext.DeepCopy()
			ext.UID = "test-uid"

			_, _, err = bc.Apply(t.Context(), dummyBundle, ext, testObjectLabels, testStorageLabels)
			require.NoError(t, err)
		})
	}

	t.Run("other preflights run even with enforcement None", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		pf := mockapplier.NewMockPreflight(ctrl)
		pf.EXPECT().Install(gomock.Any(), gomock.Any()).Return(nil).Times(1)

		helmApplier := applier.Helm{
			ActionClientGetter: &mockActionGetter{
				getClientErr: driver.ErrReleaseNotFound,
				desiredRel:   &release.Release{Info: &release.Info{Status: release.StatusDeployed}, Manifest: validManifest},
			},
			Preflights:                    []applier.Preflight{pf},
			HelmChartProvider:             DummyHelmChartProvider,
			HelmReleaseToObjectsConverter: crdObjectsConverter{},
		}
		ext := extWithPreflight(crdUpgradeSafety(ocv1.CRDUpgradeSafetyEnforcementNone))

		installSucceeded, _, err := helmApplier.Apply(t.Context(), validFS, ext, testObjectLabels, testStorageLabels)
		require.NoError(t, err)
		require.True(t, installSucceeded)
	})
}

// newCRDUpgradeSafety returns the real CRD upgrade safety preflight on top of a mocked CRD
// client, which expects exactly one CRD lookup if the preflight is expected to run, else none.
func newCRDUpgradeSafety(ctrl *gomock.Controller, wantRun bool) *crdupgradesafety.Preflight {
	crdClient := mockcrdclient.NewMockCustomResourceDefinitionInterface(ctrl)
	times := 0
	if wantRun {
		times = 1
	}
	// No existing CRD means there is nothing to break, so a preflight that runs succeeds.
	crdClient.EXPECT().Get(gomock.Any(), "widgets.example.com", gomock.Any()).
		Return(nil, apierrors.NewNotFound(schema.GroupResource{Group: "apiextensions.k8s.io", Resource: "customresourcedefinitions"}, "widgets.example.com")).
		Times(times)
	return crdupgradesafety.NewPreflight(crdClient)
}

func newPreflightHelm(t *testing.T, wantRun bool, acg *mockActionGetter) applier.Helm {
	return applier.Helm{
		ActionClientGetter:            acg,
		Preflights:                    []applier.Preflight{newCRDUpgradeSafety(gomock.NewController(t), wantRun)},
		HelmChartProvider:             DummyHelmChartProvider,
		HelmReleaseToObjectsConverter: crdObjectsConverter{},
	}
}
