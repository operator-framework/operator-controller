package generators

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/sets"
	apiregistrationv1 "k8s.io/kube-aggregator/pkg/apis/apiregistration/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/operator-framework/api/pkg/operators/v1alpha1"
	registrybundle "github.com/operator-framework/operator-registry/v2/pkg/lib/bundle"

	"github.com/operator-framework/operator-controller/internal/operator-controller/config"
	"github.com/operator-framework/operator-controller/internal/operator-controller/rukpak/bundle"
	"github.com/operator-framework/operator-controller/internal/operator-controller/rukpak/render"
	"github.com/operator-framework/operator-controller/internal/operator-controller/rukpak/util"
)

const (
	labelKubernetesNamespaceMetadataName = "kubernetes.io/metadata.name"
)

type certVolumeConfig struct {
	Name        string
	Path        string
	TLSCertPath string
	TLSKeyPath  string
}

// certVolumeConfigs contain the expected configurations for certificate volume/mounts
// that the generated Deployment resources for bundle containing webhooks and/or apiservices
// should contain.
var certVolumeConfigs = []certVolumeConfig{
	{
		Name:        "webhook-cert",
		Path:        "/tmp/k8s-webhook-server/serving-certs",
		TLSCertPath: "tls.crt",
		TLSKeyPath:  "tls.key",
	}, {
		Name:        "apiservice-cert",
		Path:        "/apiserver.local.config/certificates",
		TLSCertPath: "apiserver.crt",
		TLSKeyPath:  "apiserver.key",
	},
}

// BundleInstallNamespaceGenerator emits the install Namespace object for the system-managed
// install namespace (the default), whose complete object is resolved during Render
// setup. When the caller opted into a self-managed install namespace
// (opts.SelfManagedInstallNamespace), that namespace is assumed to already exist and this is a no-op.
func BundleInstallNamespaceGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	if opts.SelfManagedInstallNamespace {
		return nil, nil
	}
	return []client.Object{
		opts.InstallNamespaceObject,
	}, nil
}

// BundleCSVDeploymentGenerator generates all deployments defined in rv1's cluster service version (CSV). The generated
// resource aim to have parity with OLMv0 generated Deployment resources:
// - olm.targetNamespaces annotation is set with the opts.TargetNamespace value
// - olm.operatorNamespace annotation is set with the opts.InstallNamespace value
// - the deployment spec's revision history limit is set to 1
// - merges csv annotations to the deployment template's annotations
func BundleCSVDeploymentGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	if rv1 == nil {
		return nil, fmt.Errorf("bundle cannot be nil")
	}

	// collect deployments that service webhooks
	webhookDeployments := sets.Set[string]{}
	for _, wh := range rv1.CSV.Spec.WebhookDefinitions {
		webhookDeployments.Insert(wh.DeploymentName)
	}

	// collect deployments that service owned APIServices
	// GetOwnedAPIServiceDescriptions() deduplicates by group+version (GetName() identity).
	apiServiceDeployments := sets.Set[string]{}
	for _, desc := range rv1.CSV.GetOwnedAPIServiceDescriptions() {
		if desc.DeploymentName != "" {
			apiServiceDeployments.Insert(desc.DeploymentName)
		}
	}

	objs := make([]client.Object, 0, len(rv1.CSV.Spec.InstallStrategy.StrategySpec.DeploymentSpecs))
	for _, depSpec := range rv1.CSV.Spec.InstallStrategy.StrategySpec.DeploymentSpecs {
		// Add CSV annotations to template annotations
		// See https://github.com/operator-framework/operator-lifecycle-manager/blob/dfd0b2bea85038d3c0d65348bc812d297f16b8d2/pkg/controller/install/deployment.go#L142
		annotations := util.MergeMaps(rv1.CSV.Annotations, depSpec.Spec.Template.Annotations)

		// In OLMv0, CSVs are annotated with OperatorGroup information:
		// - olm.targetNamespaces: the OperatorGroup's .spec.targetNamespaces
		// - olm.operatorNamespace: the namespace where the OperatorGroup is defined (operator's install namespace)
		// See https://github.com/operator-framework/operator-lifecycle-manager/blob/dfd0b2bea85038d3c0d65348bc812d297f16b8d2/pkg/controller/operators/olm/operatorgroup.go#L279
		// When the CSVs annotations are copied to the deployment template's annotations, they bring with it these annotations
		annotations["olm.targetNamespaces"] = strings.Join(opts.TargetNamespaces, ",")
		annotations["olm.operatorNamespace"] = opts.InstallNamespace
		depSpec.Spec.Template.Annotations = annotations

		// Hardcode the deployment with RevisionHistoryLimit=1 to maintain parity with OLMv0 behaviour.
		// See https://github.com/operator-framework/operator-lifecycle-manager/blob/dfd0b2bea85038d3c0d65348bc812d297f16b8d2/pkg/controller/install/deployment.go#L177-L180
		depSpec.Spec.RevisionHistoryLimit = ptr.To(int32(1))

		deploymentResource := CreateDeploymentResource(
			depSpec.Name,
			opts.InstallNamespace,
			WithDeploymentSpec(depSpec.Spec),
			WithLabels(depSpec.Label),
		)

		secretInfo := render.CertProvisionerFor(depSpec.Name, opts).GetCertSecretInfo()
		if (webhookDeployments.Has(depSpec.Name) || apiServiceDeployments.Has(depSpec.Name)) && secretInfo != nil {
			ensureCorrectDeploymentCertVolumes(deploymentResource, *secretInfo)
		}

		// Apply deployment configuration if provided
		applyCustomConfigToDeployment(deploymentResource, opts.DeploymentConfig)

		objs = append(objs, deploymentResource)
	}
	return objs, nil
}

// BundleCSVPermissionsGenerator generates the Roles and RoleBindings based on bundle's cluster service version
// permission spec for each target namespace and, when distinct, the install namespace. If the bundle is being
// installed in AllNamespaces mode (opts.TargetNamespaces = [”]) no resources will be generated as these
// permissions will be promoted to ClusterRole/Binding(s).
func BundleCSVPermissionsGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	if rv1 == nil {
		return nil, fmt.Errorf("bundle cannot be nil")
	}

	// If we're in AllNamespaces mode permissions will be treated as clusterPermissions
	if len(opts.TargetNamespaces) == 1 && opts.TargetNamespaces[0] == "" {
		return nil, nil
	}

	permissions := rv1.CSV.Spec.InstallStrategy.StrategySpec.Permissions

	// Create namespaced RBAC in every target/watch namespace and also in the install
	// namespace when it is not already a target. Keep opts.TargetNamespaces unchanged:
	// other rendering code uses it to annotate which namespaces the operator watches.
	namespaces := append([]string(nil), opts.TargetNamespaces...)
	if opts.InstallNamespace != "" && !slices.Contains(namespaces, opts.InstallNamespace) {
		namespaces = append(namespaces, opts.InstallNamespace)
	}

	objs := make([]client.Object, 0, 2*len(namespaces)*len(permissions))
	for _, ns := range namespaces {
		for _, permission := range permissions {
			saName := saNameOrDefault(permission.ServiceAccountName)
			name := opts.UniqueNameGenerator(fmt.Sprintf("%s-%s", rv1.CSV.Name, saName), permission)

			objs = append(objs,
				CreateRoleResource(name, ns, WithRules(permission.Rules...)),
				CreateRoleBindingResource(
					name,
					ns,
					WithSubjects(rbacv1.Subject{Kind: "ServiceAccount", Namespace: opts.InstallNamespace, Name: saName}),
					WithRoleRef(rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: name}),
				),
			)
		}
	}
	return objs, nil
}

// BundleCSVClusterPermissionsGenerator generates ClusterRoles and ClusterRoleBindings based on the bundle's
// cluster service version clusterPermission spec. If the bundle is being installed in AllNamespaces mode
// (opts.TargetNamespaces = [”]), the CSV's permission spec will be promoted to ClusterRole and ClusterRoleBinding
// resources. To keep parity with OLMv0, these will also include an extra rule to get, list, watch namespaces
// (see https://github.com/operator-framework/operator-lifecycle-manager/blob/dfd0b2bea85038d3c0d65348bc812d297f16b8d2/pkg/controller/operators/olm/operatorgroup.go#L539)
// The reasoning for this added rule is:
//   - An operator author designing for both SingleNamespace and AllNamespaces install modes should
//     only declare the minimum permissions needed — i.e., no cluster-scoped permissions in its CSV.
//   - When OLM places that operator into a global OperatorGroup, it lifts the Roles to ClusterRoles.
//     But some operators may need to discover namespaces to function globally, which they didn't need
//     (and shouldn't have requested) in single-namespace mode.
//   - So OLM automatically appends get/list/watch on namespaces during the lift, bridging the gap
//     without requiring the operator author to over-request permissions upfront.
func BundleCSVClusterPermissionsGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	if rv1 == nil {
		return nil, fmt.Errorf("bundle cannot be nil")
	}
	clusterPermissions := rv1.CSV.Spec.InstallStrategy.StrategySpec.ClusterPermissions

	// If we're in AllNamespaces mode, promote the permissions to clusterPermissions
	if len(opts.TargetNamespaces) == 1 && opts.TargetNamespaces[0] == "" {
		for _, p := range rv1.CSV.Spec.InstallStrategy.StrategySpec.Permissions {
			p.Rules = append(p.Rules, rbacv1.PolicyRule{
				Verbs:     []string{"get", "list", "watch"},
				APIGroups: []string{corev1.GroupName},
				Resources: []string{"namespaces"},
			})
			clusterPermissions = append(clusterPermissions, p)
		}
	}

	objs := make([]client.Object, 0, 2*len(clusterPermissions))
	for _, permission := range clusterPermissions {
		saName := saNameOrDefault(permission.ServiceAccountName)
		name := opts.UniqueNameGenerator(fmt.Sprintf("%s-%s", rv1.CSV.Name, saName), permission)
		objs = append(objs,
			CreateClusterRoleResource(name, WithRules(permission.Rules...)),
			CreateClusterRoleBindingResource(
				name,
				WithSubjects(rbacv1.Subject{Kind: "ServiceAccount", Namespace: opts.InstallNamespace, Name: saName}),
				WithRoleRef(rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: name}),
			),
		)
	}
	return objs, nil
}

// BundleCSVServiceAccountGenerator generates ServiceAccount resources based on the bundle's cluster service version
// permission and clusterPermission spec. One ServiceAccount resource is created / referenced service account (i.e.
// if multiple permissions reference the same service account, only one resource will be generated).
// If a clusterPermission, or permission, references an empty (”) service account, this is considered to be the
// namespace 'default' service account. A resource for the namespace 'default' service account is not generated.
func BundleCSVServiceAccountGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	if rv1 == nil {
		return nil, fmt.Errorf("bundle cannot be nil")
	}
	allPermissions := append(
		rv1.CSV.Spec.InstallStrategy.StrategySpec.Permissions,
		rv1.CSV.Spec.InstallStrategy.StrategySpec.ClusterPermissions...,
	)

	serviceAccountNames := sets.Set[string]{}
	for _, permission := range allPermissions {
		serviceAccountNames.Insert(saNameOrDefault(permission.ServiceAccountName))
	}

	objs := make([]client.Object, 0, len(serviceAccountNames))
	for _, serviceAccountName := range serviceAccountNames.UnsortedList() {
		// no need to generate the default service account
		if serviceAccountName != "default" {
			objs = append(objs, CreateServiceAccountResource(serviceAccountName, opts.InstallNamespace))
		}
	}
	return objs, nil
}

// BundleCRDGenerator generates CustomResourceDefinition resources from the registry+v1 bundle. If the CRD is referenced
// by any conversion webhook defined in the bundle's cluster service version spec, the CRD is modified
// by the CertificateProvider in opts to add any annotations or modifications necessary for certificate injection.
func BundleCRDGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	if rv1 == nil {
		return nil, fmt.Errorf("bundle cannot be nil")
	}

	// collect deployments to crds with conversion webhooks
	crdToDeploymentMap := map[string]v1alpha1.WebhookDescription{}
	for _, wh := range rv1.CSV.Spec.WebhookDefinitions {
		if wh.Type != v1alpha1.ConversionWebhook {
			continue
		}
		for _, crdName := range wh.ConversionCRDs {
			if _, ok := crdToDeploymentMap[crdName]; ok {
				return nil, fmt.Errorf("custom resource definition '%s' is referenced by multiple conversion webhook definitions", crdName)
			}
			crdToDeploymentMap[crdName] = wh
		}
	}

	objs := make([]client.Object, 0, len(rv1.CRDs))
	for _, crd := range rv1.CRDs {
		cp := crd.DeepCopy()
		if cw, ok := crdToDeploymentMap[crd.Name]; ok {
			// OLMv0 behaviour parity
			// See https://github.com/operator-framework/operator-lifecycle-manager/blob/dfd0b2bea85038d3c0d65348bc812d297f16b8d2/pkg/controller/install/webhook.go#L232
			if crd.Spec.PreserveUnknownFields {
				return nil, fmt.Errorf("custom resource definition '%s' must have .spec.preserveUnknownFields set to false to let API Server call webhook to do the conversion", crd.Name)
			}

			// OLMv0 behaviour parity
			// https://github.com/operator-framework/operator-lifecycle-manager/blob/dfd0b2bea85038d3c0d65348bc812d297f16b8d2/pkg/controller/install/webhook.go#L242
			conversionWebhookPath := "/"
			if cw.WebhookPath != nil {
				conversionWebhookPath = *cw.WebhookPath
			}

			certProvisioner := render.CertProvisionerFor(cw.DeploymentName, opts)
			cp.Spec.Conversion = &apiextensionsv1.CustomResourceConversion{
				Strategy: apiextensionsv1.WebhookConverter,
				Webhook: &apiextensionsv1.WebhookConversion{
					ClientConfig: &apiextensionsv1.WebhookClientConfig{
						Service: &apiextensionsv1.ServiceReference{
							Namespace: opts.InstallNamespace,
							Name:      certProvisioner.ServiceName,
							Path:      &conversionWebhookPath,
							Port:      &cw.ContainerPort,
						},
					},
					ConversionReviewVersions: cw.AdmissionReviewVersions,
				},
			}

			if err := certProvisioner.InjectCABundle(cp); err != nil {
				return nil, err
			}
		}
		objs = append(objs, cp)
	}
	return objs, nil
}

// BundleAdditionalResourcesGenerator generates resources for the additional resources included in the
// bundle. If the bundle resource is namespace scoped, its namespace will be set to the value of opts.InstallNamespace.
func BundleAdditionalResourcesGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	if rv1 == nil {
		return nil, fmt.Errorf("bundle cannot be nil")
	}
	objs := make([]client.Object, 0, len(rv1.Others))
	for _, res := range rv1.Others {
		supported, namespaced := registrybundle.IsSupported(res.GetKind())
		if !supported {
			return nil, fmt.Errorf("bundle contains unsupported resource: Name: %v, Kind: %v", res.GetName(), res.GetKind())
		}

		obj := res.DeepCopy()
		if namespaced {
			obj.SetNamespace(opts.InstallNamespace)
		}

		objs = append(objs, obj)
	}
	return objs, nil
}

// BundleValidatingWebhookResourceGenerator generates ValidatingAdmissionWebhookConfiguration resources based on
// the bundle's cluster service version spec. The resource is modified by the CertificateProvider in opts
// to add any annotations or modifications necessary for certificate injection.
func BundleValidatingWebhookResourceGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	if rv1 == nil {
		return nil, fmt.Errorf("bundle cannot be nil")
	}

	//nolint:prealloc
	var objs []client.Object

	for _, wh := range rv1.CSV.Spec.WebhookDefinitions {
		if wh.Type != v1alpha1.ValidatingAdmissionWebhook {
			continue
		}
		certProvisioner := render.CertProvisionerFor(wh.DeploymentName, opts)
		webhookName := strings.TrimSuffix(wh.GenerateName, "-")
		webhookResource := CreateValidatingWebhookConfigurationResource(
			webhookName,
			opts.InstallNamespace,
			WithValidatingWebhooks(
				admissionregistrationv1.ValidatingWebhook{
					Name:                    webhookName,
					Rules:                   wh.Rules,
					FailurePolicy:           wh.FailurePolicy,
					MatchPolicy:             wh.MatchPolicy,
					ObjectSelector:          wh.ObjectSelector,
					SideEffects:             wh.SideEffects,
					TimeoutSeconds:          wh.TimeoutSeconds,
					AdmissionReviewVersions: wh.AdmissionReviewVersions,
					ClientConfig: admissionregistrationv1.WebhookClientConfig{
						Service: &admissionregistrationv1.ServiceReference{
							Namespace: opts.InstallNamespace,
							Name:      certProvisioner.ServiceName,
							Path:      wh.WebhookPath,
							Port:      &wh.ContainerPort,
						},
					},
					// It is safe to create a namespace selector even for cluster scoped CRs. A webhook
					// is never skipped for cluster scoped CRs.
					NamespaceSelector: getWebhookNamespaceSelector(opts.TargetNamespaces),
				},
			),
		)
		if err := certProvisioner.InjectCABundle(webhookResource); err != nil {
			return nil, err
		}
		objs = append(objs, webhookResource)
	}
	return objs, nil
}

// BundleMutatingWebhookResourceGenerator generates MutatingAdmissionWebhookConfiguration resources based on
// the bundle's cluster service version spec. The resource is modified by the CertificateProvider in opts
// to add any annotations or modifications necessary for certificate injection.
func BundleMutatingWebhookResourceGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	if rv1 == nil {
		return nil, fmt.Errorf("bundle cannot be nil")
	}

	//nolint:prealloc
	var objs []client.Object
	for _, wh := range rv1.CSV.Spec.WebhookDefinitions {
		if wh.Type != v1alpha1.MutatingAdmissionWebhook {
			continue
		}
		certProvisioner := render.CertProvisionerFor(wh.DeploymentName, opts)
		webhookName := strings.TrimSuffix(wh.GenerateName, "-")
		webhookResource := CreateMutatingWebhookConfigurationResource(
			webhookName,
			opts.InstallNamespace,
			WithMutatingWebhooks(
				admissionregistrationv1.MutatingWebhook{
					Name:                    webhookName,
					Rules:                   wh.Rules,
					FailurePolicy:           wh.FailurePolicy,
					MatchPolicy:             wh.MatchPolicy,
					ObjectSelector:          wh.ObjectSelector,
					SideEffects:             wh.SideEffects,
					TimeoutSeconds:          wh.TimeoutSeconds,
					AdmissionReviewVersions: wh.AdmissionReviewVersions,
					ClientConfig: admissionregistrationv1.WebhookClientConfig{
						Service: &admissionregistrationv1.ServiceReference{
							Namespace: opts.InstallNamespace,
							Name:      certProvisioner.ServiceName,
							Path:      wh.WebhookPath,
							Port:      &wh.ContainerPort,
						},
					},
					ReinvocationPolicy: wh.ReinvocationPolicy,
					// It is safe to create a namespace selector even for cluster scoped CRs. A webhook
					// is never skipped for cluster scoped CRs.
					NamespaceSelector: getWebhookNamespaceSelector(opts.TargetNamespaces),
				},
			),
		)
		if err := certProvisioner.InjectCABundle(webhookResource); err != nil {
			return nil, err
		}
		objs = append(objs, webhookResource)
	}
	return objs, nil
}

// BundleCSVAPIServiceGenerator generates APIService resources and the supporting RBAC
// for each entry in csv.spec.apiservicedefinitions.owned, matching OLMv0 behavior:
//
//   - APIService object (group+version, service reference, CA bundle injection)
//   - ClusterRoleBinding <service>-system:auth-delegator — lets kube-apiserver delegate
//     TokenReview/SubjectAccessReview to the extension API server (required for aggregation auth)
//   - RoleBinding <service>-auth-reader in kube-system — lets the extension API server read
//     the extension-apiserver-authentication ConfigMap (required for reading client CA config)
//
// Priority values follow OLMv0 conventions: GroupPriorityMinimum=2000, VersionPriority=15.
func BundleCSVAPIServiceGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	if rv1 == nil {
		return nil, fmt.Errorf("bundle cannot be nil")
	}

	// Build a map from deployment name → ServiceAccount name for RBAC subject lookup.
	depSAName := make(map[string]string, len(rv1.CSV.Spec.InstallStrategy.StrategySpec.DeploymentSpecs))
	for _, dep := range rv1.CSV.Spec.InstallStrategy.StrategySpec.DeploymentSpecs {
		depSAName[dep.Name] = saNameOrDefault(dep.Spec.Template.Spec.ServiceAccountName)
	}

	// GetOwnedAPIServiceDescriptions() deduplicates by group+version (GetName() identity),
	// preventing duplicate APIService objects when multiple Kinds share the same group+version.
	// Track which deployments have already had RBAC emitted; multiple group+versions can share
	// a single deployment and must not produce duplicate ClusterRoleBinding/RoleBinding objects.
	generatedRBACForDeployment := sets.New[string]()
	var objs []client.Object
	for _, desc := range rv1.CSV.GetOwnedAPIServiceDescriptions() {
		if desc.DeploymentName == "" {
			return nil, fmt.Errorf("owned APIService %q has no deploymentName", desc.GetName())
		}
		certProvisioner := render.CertProvisionerFor(desc.DeploymentName, opts)

		containerPort, err := resolveAPIServicePort(desc.ContainerPort)
		if err != nil {
			return nil, fmt.Errorf("invalid port for owned APIService %q: %w", desc.GetName(), err)
		}

		apiService := &apiregistrationv1.APIService{
			TypeMeta: metav1.TypeMeta{
				APIVersion: "apiregistration.k8s.io/v1",
				Kind:       "APIService",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name: desc.GetName(), // "<version>.<group>"
			},
			Spec: apiregistrationv1.APIServiceSpec{
				Group:                desc.Group,
				Version:              desc.Version,
				GroupPriorityMinimum: 2000,
				VersionPriority:      15,
				Service: &apiregistrationv1.ServiceReference{
					Namespace: opts.InstallNamespace,
					Name:      certProvisioner.ServiceName,
					Port:      &containerPort,
				},
				InsecureSkipTLSVerify: false,
			},
		}

		if err := certProvisioner.InjectCABundle(apiService); err != nil {
			return nil, err
		}
		objs = append(objs, apiService)

		// Emit RBAC once per deployment — multiple group+versions may share one deployment,
		// and creating duplicate ClusterRoleBinding/RoleBinding names would be rejected by k8s.
		if !generatedRBACForDeployment.Has(desc.DeploymentName) {
			generatedRBACForDeployment.Insert(desc.DeploymentName)

			configuredSAName, ok := depSAName[desc.DeploymentName]
			if !ok {
				return nil, fmt.Errorf(
					"owned APIService %q references deployment %q which does not exist in the CSV install spec",
					desc.GetName(), desc.DeploymentName,
				)
			}
			saName := saNameOrDefault(configuredSAName)
			subject := rbacv1.Subject{
				Kind:      "ServiceAccount",
				Name:      saName,
				Namespace: opts.InstallNamespace,
			}

			// ClusterRoleBinding: <service>-system:auth-delegator
			// Grants the extension API server's SA the system:auth-delegator ClusterRole so
			// kube-apiserver can delegate TokenReview/SubjectAccessReview requests to it.
			// Mirrors OLMv0 behavior: pkg/controller/install/certresources.go:500-520
			objs = append(objs, CreateClusterRoleBindingResource(
				certProvisioner.ServiceName+"-system:auth-delegator",
				WithSubjects(subject),
				WithRoleRef(rbacv1.RoleRef{
					APIGroup: rbacv1.GroupName,
					Kind:     "ClusterRole",
					Name:     "system:auth-delegator",
				}),
			))

			// RoleBinding: <service>-auth-reader in kube-system
			// Allows the extension API server's SA to read the extension-apiserver-authentication
			// ConfigMap in kube-system, which contains the cluster's client CA and request-header config.
			// Mirrors OLMv0 behavior: pkg/controller/install/certresources.go:522-537
			objs = append(objs, CreateRoleBindingResource(
				certProvisioner.ServiceName+"-auth-reader",
				"kube-system",
				WithSubjects(subject),
				WithRoleRef(rbacv1.RoleRef{
					APIGroup: rbacv1.GroupName,
					Kind:     "Role",
					Name:     "extension-apiserver-authentication-reader",
				}),
			))
		}
	}
	return objs, nil
}

// BundleDeploymentServiceResourceGenerator generates Service resources that support, e.g. the webhooks,
// defined in the bundle's cluster service version spec. The resource is modified by the CertificateProvider in opts
// to add any annotations or modifications necessary for certificate injection.
func BundleDeploymentServiceResourceGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	if rv1 == nil {
		return nil, fmt.Errorf("bundle cannot be nil")
	}

	// collect service ports from webhooks and owned APIService definitions
	servicePortsByDeployment := map[string]sets.Set[corev1.ServicePort]{}
	for _, wh := range rv1.CSV.Spec.WebhookDefinitions {
		if _, ok := servicePortsByDeployment[wh.DeploymentName]; !ok {
			servicePortsByDeployment[wh.DeploymentName] = sets.Set[corev1.ServicePort]{}
		}
		servicePortsByDeployment[wh.DeploymentName].Insert(getWebhookServicePort(wh))
	}
	// GetOwnedAPIServiceDescriptions() deduplicates by group+version identity.
	for _, desc := range rv1.CSV.GetOwnedAPIServiceDescriptions() {
		if desc.DeploymentName == "" {
			return nil, fmt.Errorf("owned APIService %q has no deploymentName", desc.GetName())
		}
		port, err := resolveAPIServicePort(desc.ContainerPort)
		if err != nil {
			return nil, fmt.Errorf("invalid port for owned APIService %q: %w", desc.GetName(), err)
		}
		if _, ok := servicePortsByDeployment[desc.DeploymentName]; !ok {
			servicePortsByDeployment[desc.DeploymentName] = sets.Set[corev1.ServicePort]{}
		}
		apiSvcPort := corev1.ServicePort{
			Name:       strconv.Itoa(int(port)),
			Port:       port,
			TargetPort: intstr.FromInt32(port),
		}
		// Detect conflicts: if the deployment already has a port with the same port
		// number but different configuration (e.g., a webhook with a different TargetPort),
		// reject rather than generate an invalid Service with duplicate port numbers.
		for existing := range servicePortsByDeployment[desc.DeploymentName] {
			if existing.Port == port && existing != apiSvcPort {
				return nil, fmt.Errorf(
					"deployment %q has a Service port conflict: APIService port %d conflicts with an existing webhook or APIService port configuration",
					desc.DeploymentName, port,
				)
			}
		}
		servicePortsByDeployment[desc.DeploymentName].Insert(apiSvcPort)
	}

	objs := make([]client.Object, 0, len(servicePortsByDeployment))
	for _, deploymentSpec := range rv1.CSV.Spec.InstallStrategy.StrategySpec.DeploymentSpecs {
		if _, ok := servicePortsByDeployment[deploymentSpec.Name]; !ok {
			continue
		}

		servicePorts := servicePortsByDeployment[deploymentSpec.Name]
		ports := servicePorts.UnsortedList()
		slices.SortStableFunc(ports, func(a, b corev1.ServicePort) int {
			return cmp.Or(cmp.Compare(a.Port, b.Port), cmp.Compare(a.TargetPort.IntValue(), b.TargetPort.IntValue()))
		})

		var labelSelector map[string]string
		if deploymentSpec.Spec.Selector != nil {
			labelSelector = deploymentSpec.Spec.Selector.MatchLabels
		}

		certProvisioner := render.CertProvisionerFor(deploymentSpec.Name, opts)
		serviceResource := CreateServiceResource(
			certProvisioner.ServiceName,
			opts.InstallNamespace,
			WithServiceSpec(
				corev1.ServiceSpec{
					Ports:    ports,
					Selector: labelSelector,
				},
			),
		)

		if err := certProvisioner.InjectCABundle(serviceResource); err != nil {
			return nil, err
		}
		objs = append(objs, serviceResource)
	}

	return objs, nil
}

// CertProviderResourceGenerator generates any resources necessary for the CertificateProvider
// in opts to function correctly, e.g. Issuer or Certificate resources.
// It covers both webhook-serving and APIService-serving deployments: both require a
// certificate so that the CA bundle injected onto the webhook/APIService object is valid.
// Omitting an APIService deployment would leave the injected cert-manager annotation
// pointing at a non-existent Certificate, causing API aggregation TLS failures.
func CertProviderResourceGenerator(rv1 *bundle.RegistryV1, opts render.Options) ([]client.Object, error) {
	deploymentsNeedingCerts := sets.Set[string]{}

	for _, wh := range rv1.CSV.Spec.WebhookDefinitions {
		deploymentsNeedingCerts.Insert(wh.DeploymentName)
	}
	for _, desc := range rv1.CSV.GetOwnedAPIServiceDescriptions() {
		if desc.DeploymentName != "" {
			deploymentsNeedingCerts.Insert(desc.DeploymentName)
		}
	}

	var objs []client.Object
	for _, depName := range deploymentsNeedingCerts.UnsortedList() {
		certCfg := render.CertProvisionerFor(depName, opts)
		certObjs, err := certCfg.AdditionalObjects()
		if err != nil {
			return nil, err
		}
		for _, certObj := range certObjs {
			objs = append(objs, &certObj)
		}
	}
	return objs, nil
}

func saNameOrDefault(saName string) string {
	return cmp.Or(saName, "default")
}

// resolveAPIServicePort returns the effective container port for an APIServiceDescription,
// defaulting zero to 443 and rejecting values outside the valid Kubernetes port range [1,65535].
func resolveAPIServicePort(raw int32) (int32, error) {
	port := raw
	if port == 0 {
		port = 443
	}
	if port < 1 || port > 65535 {
		return 0, fmt.Errorf("APIServiceDescription.ContainerPort %d is outside the valid Kubernetes port range [1, 65535]", raw)
	}
	return port, nil
}

func getWebhookServicePort(wh v1alpha1.WebhookDescription) corev1.ServicePort {
	containerPort := int32(443)
	if wh.ContainerPort > 0 {
		containerPort = wh.ContainerPort
	}

	targetPort := intstr.FromInt32(containerPort)
	if wh.TargetPort != nil {
		targetPort = *wh.TargetPort
	}

	return corev1.ServicePort{
		Name:       strconv.Itoa(int(containerPort)),
		Port:       containerPort,
		TargetPort: targetPort,
	}
}

// ensureCorrectDeploymentCertVolumes ensures the deployment has the correct certificate volume mounts by
// - removing all existing volumes with protected certificate volume names (i.e. webhook-cert and apiservice-cert)
// - removing all existing volumes that point to the protected certificate paths (e.g. /tmp/k8s-webhook-server/serving-certs)
// - adding the correct certificate volumes with the correct configuration
// - applying the same changes to all container volume mounts
func ensureCorrectDeploymentCertVolumes(dep *appsv1.Deployment, certSecretInfo render.CertSecretInfo) {
	// collect volumes and paths to replace
	volumesToRemove := sets.New[string]()
	protectedVolumePaths := sets.New[string]()
	certVolumes := make([]corev1.Volume, 0, len(certVolumeConfigs))
	certVolumeMounts := make([]corev1.VolumeMount, 0, len(certVolumeConfigs))
	for _, cfg := range certVolumeConfigs {
		volumesToRemove.Insert(cfg.Name)
		protectedVolumePaths.Insert(cfg.Path)
		certVolumes = append(certVolumes, corev1.Volume{
			Name: cfg.Name,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: certSecretInfo.SecretName,
					Items: []corev1.KeyToPath{
						{
							Key:  certSecretInfo.CertificateKey,
							Path: cfg.TLSCertPath,
						},
						{
							Key:  certSecretInfo.PrivateKeyKey,
							Path: cfg.TLSKeyPath,
						},
					},
				},
			},
		})
		certVolumeMounts = append(certVolumeMounts, corev1.VolumeMount{
			Name:      cfg.Name,
			MountPath: cfg.Path,
		})
	}

	for _, c := range dep.Spec.Template.Spec.Containers {
		for _, containerVolumeMount := range c.VolumeMounts {
			if protectedVolumePaths.Has(containerVolumeMount.MountPath) {
				volumesToRemove.Insert(containerVolumeMount.Name)
			}
		}
	}

	// update pod volumes
	dep.Spec.Template.Spec.Volumes = slices.Concat(
		slices.DeleteFunc(dep.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
			return volumesToRemove.Has(v.Name)
		}),
		certVolumes,
	)

	// update container volume mounts
	for i := range dep.Spec.Template.Spec.Containers {
		dep.Spec.Template.Spec.Containers[i].VolumeMounts = slices.Concat(
			slices.DeleteFunc(dep.Spec.Template.Spec.Containers[i].VolumeMounts, func(v corev1.VolumeMount) bool {
				return volumesToRemove.Has(v.Name)
			}),
			certVolumeMounts,
		)
	}
}

// getWebhookNamespaceSelector returns a label selector that matches any namespace in targetNamespaces.
// If targetNamespaces is empty, nil, or includes "" (signifying all namespaces) nil is returned.
func getWebhookNamespaceSelector(targetNamespaces []string) *metav1.LabelSelector {
	if len(targetNamespaces) > 0 && !slices.Contains(targetNamespaces, "") {
		return &metav1.LabelSelector{
			MatchExpressions: []metav1.LabelSelectorRequirement{
				{
					Key:      labelKubernetesNamespaceMetadataName,
					Operator: metav1.LabelSelectorOpIn,
					Values:   targetNamespaces,
				},
			},
		}
	}
	return nil
}

// applyCustomConfigToDeployment applies the deployment configuration to all containers in the deployment.
// It follows OLMv0 behavior for applying configuration to deployments.
// See https://github.com/operator-framework/operator-lifecycle-manager/blob/v0.39.0/pkg/controller/operators/olm/overrides/inject/inject.go
func applyCustomConfigToDeployment(deployment *appsv1.Deployment, config *config.DeploymentConfig) {
	if config == nil {
		return
	}

	// Apply all configuration modifications following OLMv0 behavior
	applyEnvironmentConfig(deployment, config)
	applyEnvironmentFromConfig(deployment, config)
	applyVolumeConfig(deployment, config)
	applyVolumeMountConfig(deployment, config)
	applyTolerationsConfig(deployment, config)
	applyResourcesConfig(deployment, config)
	applyNodeSelectorConfig(deployment, config)
	applyAffinityConfig(deployment, config)
	applyAnnotationsConfig(deployment, config)
}

// applyEnvironmentConfig applies environment variables to all containers in the deployment.
// Environment variables from config override existing environment variables with the same name.
// This follows OLMv0 behavior:
// https://github.com/operator-framework/operator-lifecycle-manager/blob/v0.39.0/pkg/controller/operators/olm/overrides/inject/inject.go#L11-L27
func applyEnvironmentConfig(deployment *appsv1.Deployment, config *config.DeploymentConfig) {
	if len(config.Env) == 0 {
		return
	}

	for i := range deployment.Spec.Template.Spec.Containers {
		container := &deployment.Spec.Template.Spec.Containers[i]

		// Create a map to track existing env var names for override behavior
		existingEnvMap := make(map[string]int)
		for idx, env := range container.Env {
			existingEnvMap[env.Name] = idx
		}

		// Apply config env vars, overriding existing ones with same name
		for _, configEnv := range config.Env {
			if existingIdx, exists := existingEnvMap[configEnv.Name]; exists {
				// Override existing env var
				container.Env[existingIdx] = configEnv
			} else {
				// Append new env var
				container.Env = append(container.Env, configEnv)
			}
		}
	}
}

// applyEnvironmentFromConfig appends EnvFrom sources to all containers in the deployment.
// Duplicate EnvFrom sources are not added.
// This follows OLMv0 behavior:
// https://github.com/operator-framework/operator-lifecycle-manager/blob/v0.39.0/pkg/controller/operators/olm/overrides/inject/inject.go#L65-L81
func applyEnvironmentFromConfig(deployment *appsv1.Deployment, config *config.DeploymentConfig) {
	if len(config.EnvFrom) == 0 {
		return
	}

	for i := range deployment.Spec.Template.Spec.Containers {
		container := &deployment.Spec.Template.Spec.Containers[i]

		// Check for duplicates before appending
		for _, configEnvFrom := range config.EnvFrom {
			isDuplicate := false
			for _, existingEnvFrom := range container.EnvFrom {
				if reflect.DeepEqual(existingEnvFrom, configEnvFrom) {
					isDuplicate = true
					break
				}
			}
			if !isDuplicate {
				container.EnvFrom = append(container.EnvFrom, configEnvFrom)
			}
		}
	}
}

// applyVolumeConfig merges volumes into the deployment's pod spec.
// Volumes from config override existing volumes with the same name.
// This differs from OLMv0, which appends volumes without checking for duplicates:
// https://github.com/operator-framework/operator-lifecycle-manager/blob/v0.39.0/pkg/controller/operators/olm/overrides/inject/inject.go#L104-L117
func applyVolumeConfig(deployment *appsv1.Deployment, config *config.DeploymentConfig) {
	if len(config.Volumes) == 0 {
		return
	}

	existingVolMap := make(map[string]int, len(deployment.Spec.Template.Spec.Volumes))
	for i, vol := range deployment.Spec.Template.Spec.Volumes {
		existingVolMap[vol.Name] = i
	}

	for _, configVol := range config.Volumes {
		if idx, exists := existingVolMap[configVol.Name]; exists {
			deployment.Spec.Template.Spec.Volumes[idx] = configVol
		} else {
			deployment.Spec.Template.Spec.Volumes = append(deployment.Spec.Template.Spec.Volumes, configVol)
		}
	}
}

// applyVolumeMountConfig merges volume mounts into all containers in the deployment.
// Volume mounts from config override existing volume mounts with the same name.
// This differs from OLMv0, which appends volume mounts without checking for duplicates:
// https://github.com/operator-framework/operator-lifecycle-manager/blob/v0.39.0/pkg/controller/operators/olm/overrides/inject/inject.go#L149-L165
func applyVolumeMountConfig(deployment *appsv1.Deployment, config *config.DeploymentConfig) {
	if len(config.VolumeMounts) == 0 {
		return
	}

	for i := range deployment.Spec.Template.Spec.Containers {
		container := &deployment.Spec.Template.Spec.Containers[i]

		existingMountMap := make(map[string]int, len(container.VolumeMounts))
		for idx, mount := range container.VolumeMounts {
			existingMountMap[mount.Name] = idx
		}

		for _, configMount := range config.VolumeMounts {
			if idx, exists := existingMountMap[configMount.Name]; exists {
				container.VolumeMounts[idx] = configMount
			} else {
				container.VolumeMounts = append(container.VolumeMounts, configMount)
			}
		}
	}
}

// applyTolerationsConfig appends tolerations to the deployment's pod spec.
// Duplicate tolerations are not added.
// This follows OLMv0 behavior:
// https://github.com/operator-framework/operator-lifecycle-manager/blob/v0.39.0/pkg/controller/operators/olm/overrides/inject/inject.go#L197-L209
func applyTolerationsConfig(deployment *appsv1.Deployment, config *config.DeploymentConfig) {
	if len(config.Tolerations) == 0 {
		return
	}

	// Check for duplicates before appending
	for _, configToleration := range config.Tolerations {
		isDuplicate := false
		for _, existingToleration := range deployment.Spec.Template.Spec.Tolerations {
			if reflect.DeepEqual(existingToleration, configToleration) {
				isDuplicate = true
				break
			}
		}
		if !isDuplicate {
			deployment.Spec.Template.Spec.Tolerations = append(deployment.Spec.Template.Spec.Tolerations, configToleration)
		}
	}
}

// applyResourcesConfig applies resource requirements to all containers in the deployment.
// This completely replaces existing resource requirements.
// This follows OLMv0 behavior:
// https://github.com/operator-framework/operator-lifecycle-manager/blob/v0.39.0/pkg/controller/operators/olm/overrides/inject/inject.go#L236-L255
func applyResourcesConfig(deployment *appsv1.Deployment, config *config.DeploymentConfig) {
	if config.Resources == nil {
		return
	}

	for i := range deployment.Spec.Template.Spec.Containers {
		container := &deployment.Spec.Template.Spec.Containers[i]
		container.Resources = *config.Resources
	}
}

// applyNodeSelectorConfig applies node selector to the deployment's pod spec.
// This completely replaces existing node selector.
// This follows OLMv0 behavior:
// https://github.com/operator-framework/operator-lifecycle-manager/blob/v0.39.0/pkg/controller/operators/olm/overrides/inject/inject.go#L257-L271
func applyNodeSelectorConfig(deployment *appsv1.Deployment, config *config.DeploymentConfig) {
	if config.NodeSelector == nil {
		return
	}

	deployment.Spec.Template.Spec.NodeSelector = config.NodeSelector
}

// isAffinityEmpty checks if an Affinity object is semantically empty.
// This accounts for YAML unmarshaling which creates empty slices instead of nil.
func isAffinityEmpty(a *corev1.Affinity) bool {
	if a == nil {
		return true
	}
	return isNodeAffinityEmpty(a.NodeAffinity) &&
		isPodAffinityEmpty(a.PodAffinity) &&
		isPodAntiAffinityEmpty(a.PodAntiAffinity)
}

// isNodeAffinityEmpty checks if a NodeAffinity object is semantically empty.
func isNodeAffinityEmpty(na *corev1.NodeAffinity) bool {
	if na == nil {
		return true
	}
	requiredEmpty := na.RequiredDuringSchedulingIgnoredDuringExecution == nil ||
		len(na.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms) == 0
	return requiredEmpty && len(na.PreferredDuringSchedulingIgnoredDuringExecution) == 0
}

// isPodAffinityEmpty checks if a PodAffinity object is semantically empty.
func isPodAffinityEmpty(pa *corev1.PodAffinity) bool {
	if pa == nil {
		return true
	}
	return len(pa.RequiredDuringSchedulingIgnoredDuringExecution) == 0 &&
		len(pa.PreferredDuringSchedulingIgnoredDuringExecution) == 0
}

// isPodAntiAffinityEmpty checks if a PodAntiAffinity object is semantically empty.
func isPodAntiAffinityEmpty(paa *corev1.PodAntiAffinity) bool {
	if paa == nil {
		return true
	}
	return len(paa.RequiredDuringSchedulingIgnoredDuringExecution) == 0 &&
		len(paa.PreferredDuringSchedulingIgnoredDuringExecution) == 0
}

// applyAffinityConfig applies affinity configuration to the deployment's pod spec.
// This follows OLMv0 behavior where:
//   - nil affinity means "don't touch" the deployment's existing affinity
//   - empty affinity ({}) means "erase" the deployment's existing affinity
//   - non-nil sub-attributes override the corresponding deployment sub-attributes
//   - nil sub-attributes within a non-empty affinity are left unchanged
//   - empty sub-attributes ({}) erase the corresponding deployment sub-attributes
//
// See: https://github.com/operator-framework/operator-lifecycle-manager/blob/v0.39.0/pkg/controller/operators/olm/overrides/inject/inject.go#L273-L341
func applyAffinityConfig(deployment *appsv1.Deployment, config *config.DeploymentConfig) {
	if config.Affinity == nil {
		return
	}

	podSpec := &deployment.Spec.Template.Spec

	// Check if the config specifies an empty affinity object with all fields unset.
	// This is different from having empty sub-fields - an empty affinity {} with no fields
	// means erase everything, while affinity with empty sub-fields means selectively erase.
	configHasNoFields := config.Affinity.NodeAffinity == nil &&
		config.Affinity.PodAffinity == nil &&
		config.Affinity.PodAntiAffinity == nil

	if configHasNoFields {
		// Config is affinity: {} with no fields - erase entire affinity
		podSpec.Affinity = nil
		return
	}

	if podSpec.Affinity == nil {
		podSpec.Affinity = &corev1.Affinity{}
	}

	if config.Affinity.NodeAffinity != nil {
		if isNodeAffinityEmpty(config.Affinity.NodeAffinity) {
			podSpec.Affinity.NodeAffinity = nil
		} else {
			podSpec.Affinity.NodeAffinity = config.Affinity.NodeAffinity
		}
	}

	if config.Affinity.PodAffinity != nil {
		if isPodAffinityEmpty(config.Affinity.PodAffinity) {
			podSpec.Affinity.PodAffinity = nil
		} else {
			podSpec.Affinity.PodAffinity = config.Affinity.PodAffinity
		}
	}

	if config.Affinity.PodAntiAffinity != nil {
		if isPodAntiAffinityEmpty(config.Affinity.PodAntiAffinity) {
			podSpec.Affinity.PodAntiAffinity = nil
		} else {
			podSpec.Affinity.PodAntiAffinity = config.Affinity.PodAntiAffinity
		}
	}

	if isAffinityEmpty(podSpec.Affinity) {
		podSpec.Affinity = nil
	}
}

// applyAnnotationsConfig applies annotations to the deployment and its pod template.
// Existing deployment and pod annotations take precedence over config annotations (no override).
// This follows OLMv0 behavior:
// https://github.com/operator-framework/operator-lifecycle-manager/blob/v0.39.0/pkg/controller/operators/olm/overrides/inject/inject.go#L343-L378
func applyAnnotationsConfig(deployment *appsv1.Deployment, config *config.DeploymentConfig) {
	if len(config.Annotations) == 0 {
		return
	}

	// Apply to deployment metadata
	if deployment.Annotations == nil {
		deployment.Annotations = make(map[string]string)
	}
	for key, value := range config.Annotations {
		if _, exists := deployment.Annotations[key]; !exists {
			deployment.Annotations[key] = value
		}
	}

	// Apply to pod template metadata
	if deployment.Spec.Template.Annotations == nil {
		deployment.Spec.Template.Annotations = make(map[string]string)
	}
	for key, value := range config.Annotations {
		if _, exists := deployment.Spec.Template.Annotations[key]; !exists {
			deployment.Spec.Template.Annotations[key] = value
		}
	}
}
