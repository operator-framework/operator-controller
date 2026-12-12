package manifests_test

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/utils/ptr"
)

func TestObjectControllerManifests(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		values                 string
		wantObjectController   bool
		wantOperatorController bool
		wantCatalogd           bool
		wantErr                string
	}{
		{name: "standard", values: `{}`, wantOperatorController: true, wantCatalogd: true},
		{name: "conflicting Boxcutter gate", values: `options: {featureSet: experimental, operatorController: {features: {enabled: [BoxcutterRuntime], disabled: [BoxcutterRuntime]}}}`, wantErr: "BoxcutterRuntime cannot appear in both options.operatorController.features.enabled and options.operatorController.features.disabled"},
		{name: "experimental with Boxcutter", values: `options: {featureSet: experimental, operatorController: {features: {enabled: [BoxcutterRuntime], disabled: []}}}`, wantObjectController: true, wantOperatorController: true, wantCatalogd: true},
		{name: "cannot disable object-controller with Boxcutter", values: `options: {featureSet: experimental, objectController: {enabled: false}, operatorController: {features: {enabled: [BoxcutterRuntime], disabled: []}}}`, wantErr: "options.objectController.enabled=false is incompatible with enabled BoxcutterRuntime"},
		{name: "conflicting Boxcutter gate with object-controller disabled", values: `options: {featureSet: experimental, objectController: {enabled: false}, operatorController: {features: {enabled: [BoxcutterRuntime], disabled: [BoxcutterRuntime]}}}`, wantErr: "BoxcutterRuntime cannot appear in both options.operatorController.features.enabled and options.operatorController.features.disabled"},
		{name: "conflicting Boxcutter gate with object-controller enabled", values: `options: {featureSet: experimental, objectController: {enabled: true}, operatorController: {features: {enabled: [BoxcutterRuntime], disabled: [BoxcutterRuntime]}}}`, wantErr: "BoxcutterRuntime cannot appear in both options.operatorController.features.enabled and options.operatorController.features.disabled"},
		{name: "explicitly disabled with inactive Boxcutter", values: `options: {featureSet: experimental, objectController: {enabled: false}, operatorController: {features: {enabled: [], disabled: [BoxcutterRuntime]}}}`, wantOperatorController: true, wantCatalogd: true},
		{name: "standalone", values: `options: {featureSet: experimental, objectController: {enabled: true}, operatorController: {enabled: false}, catalogd: {enabled: false}}`, wantObjectController: true},
		{name: "standalone with inactive conflicting Boxcutter gate", values: `options: {featureSet: experimental, objectController: {enabled: true}, operatorController: {enabled: false, features: {enabled: [BoxcutterRuntime], disabled: [BoxcutterRuntime]}}, catalogd: {enabled: false}}`, wantObjectController: true},
		{name: "standalone with cert-manager", values: `options: {featureSet: experimental, objectController: {enabled: true}, operatorController: {enabled: false}, catalogd: {enabled: false}, certManager: {enabled: true}}`, wantObjectController: true},
		{name: "explicitly disabled", values: `options: {featureSet: experimental, objectController: {enabled: false}}`, wantOperatorController: true, wantCatalogd: true},
		{name: "operator-controller only", values: `options: {catalogd: {enabled: false}}`, wantOperatorController: true},
		{name: "operator-controller with Helm", values: `options: {featureSet: experimental, catalogd: {enabled: false}, operatorController: {features: {enabled: [WebhookProviderOpenshiftServiceCA], disabled: [BoxcutterRuntime]}}}`, wantOperatorController: true},
		{name: "operator-controller with Boxcutter", values: `options: {featureSet: experimental, catalogd: {enabled: false}, operatorController: {features: {enabled: [BoxcutterRuntime], disabled: []}}}`, wantObjectController: true, wantOperatorController: true},
		{name: "catalogd only", values: `options: {featureSet: experimental, operatorController: {enabled: false, features: {enabled: [BoxcutterRuntime]}}}`, wantCatalogd: true},
		{name: "standard cannot enable experimental API", values: `options: {objectController: {enabled: true}}`, wantErr: "objectController requires options.featureSet=experimental"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rendered, err := renderChart(t, tc.values)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			objects := map[string]*unstructured.Unstructured{}
			seen := map[string]struct{}{}
			for _, content := range rendered {
				decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(content), 4096)
				for {
					obj := &unstructured.Unstructured{}
					err := decoder.Decode(obj)
					if errors.Is(err, io.EOF) {
						break
					}
					require.NoError(t, err)
					if obj.GetKind() != "" {
						key := obj.GetKind() + "/" + obj.GetName()
						resourceKey := obj.GetKind() + "/" + obj.GetNamespace() + "/" + obj.GetName()
						require.NotContains(t, seen, resourceKey, "duplicate resource")
						seen[resourceKey] = struct{}{}
						objects[key] = obj
					}
				}
			}
			for name, enabled := range map[string]bool{"object-controller": tc.wantObjectController, "operator-controller": tc.wantOperatorController, "catalogd": tc.wantCatalogd} {
				require.Equal(t, enabled, objects["Deployment/"+name+"-controller-manager"] != nil, name)
			}
			require.Equal(t, tc.wantOperatorController, objects["CustomResourceDefinition/clusterextensions.olm.operatorframework.io"] != nil)
			require.Equal(t, tc.wantCatalogd, objects["CustomResourceDefinition/clustercatalogs.olm.operatorframework.io"] != nil)
			require.Equal(t, tc.wantObjectController, objects["CustomResourceDefinition/clusterobjectsets.olm.operatorframework.io"] != nil)
			for _, resource := range []string{
				"ServiceAccount/object-controller-controller-manager", "ClusterRoleBinding/object-controller-cluster-admin-rolebinding",
				"Role/object-controller-leader-election-role", "RoleBinding/object-controller-leader-election-rolebinding",
				"Service/object-controller-service", "NetworkPolicy/object-controller-controller-manager",
			} {
				require.Equal(t, tc.wantObjectController, objects[resource] != nil, resource)
			}
			if tc.wantObjectController {
				deployment := objects["Deployment/object-controller-controller-manager"]
				sa, _, err := unstructured.NestedString(deployment.Object, "spec", "template", "spec", "serviceAccountName")
				require.NoError(t, err)
				require.Equal(t, "object-controller-controller-manager", sa)
			}
		})
	}
}

func TestConfigurableMetadata(t *testing.T) {
	rendered, err := renderChart(t, `options:
  featureSet: experimental
  certManager:
    enabled: true
  catalogd:
    deployment:
      podAnnotations:
        example.com/pod: catalogd
    service:
      annotations:
        example.com/service: catalogd
    webhook:
      annotations:
        example.com/webhook: "true"
        cert-manager.io/inject-ca-from-secret: custom-ca
  objectController:
    enabled: true
    deployment:
      podAnnotations:
        example.com/pod: object-controller
    service:
      annotations:
        example.com/service: object-controller
  operatorController:
    deployment:
      podAnnotations:
        example.com/pod: operator-controller
        kubectl.kubernetes.io/default-container: custom-container
    service:
      annotations:
        example.com/service: operator-controller
        olm.operatorframework.io/feature-set: custom-feature-set
namespaces:
  olmv1:
    annotations:
      example.com/namespace: ""
    labels:
      example.com/group: "true"
      pod-security.kubernetes.io/enforce: restricted
    podSecurityProfile: baseline
`)
	require.NoError(t, err)

	for _, tc := range []struct {
		template string
		path     []string
		want     map[string]string
	}{
		{"namespace.yml", []string{"metadata", "annotations"}, map[string]string{"example.com/namespace": ""}},
		{"namespace.yml", []string{"metadata", "labels"}, map[string]string{
			"example.com/group": "true", "pod-security.kubernetes.io/audit": "baseline",
			"pod-security.kubernetes.io/enforce": "baseline", "pod-security.kubernetes.io/warn": "baseline",
		}},
		{"service-olmv1-system-catalogd-service.yml", []string{"metadata", "annotations"}, map[string]string{"example.com/service": "catalogd"}},
		{"service-olmv1-system-object-controller-service.yml", []string{"metadata", "annotations"}, map[string]string{"example.com/service": "object-controller"}},
		{"service-olmv1-system-operator-controller-service.yml", []string{"metadata", "annotations"}, map[string]string{
			"example.com/service": "operator-controller", "olm.operatorframework.io/feature-set": "experimental",
		}},
		{"mutatingwebhookconfiguration-catalogd-mutating-webhook-configuration.yml", []string{"metadata", "annotations"}, map[string]string{
			"example.com/webhook": "true", "cert-manager.io/inject-ca-from-secret": "cert-manager/olmv1-ca",
		}},
		{"deployment-olmv1-system-catalogd-controller-manager.yml", []string{"spec", "template", "metadata", "annotations"}, map[string]string{"example.com/pod": "catalogd"}},
		{"deployment-olmv1-system-object-controller-controller-manager.yml", []string{"spec", "template", "metadata", "annotations"}, map[string]string{"example.com/pod": "object-controller"}},
		{"deployment-olmv1-system-operator-controller-controller-manager.yml", []string{"spec", "template", "metadata", "annotations"}, map[string]string{
			"example.com/pod": "operator-controller", "kubectl.kubernetes.io/default-container": "manager",
		}},
	} {
		t.Run(tc.template+"/"+strings.Join(tc.path, "/"), func(t *testing.T) {
			var object unstructured.Unstructured
			decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(rendered["olmv1/templates/"+tc.template]), 4096)
			require.NoError(t, decoder.Decode(&object))
			metadata, found, err := unstructured.NestedStringMap(object.Object, tc.path...)
			require.NoError(t, err)
			require.True(t, found)
			for key, value := range tc.want {
				require.Contains(t, metadata, key)
				require.Equal(t, value, metadata[key], key)
			}
		})
	}
}

func TestCatalogdExtraRBACRules(t *testing.T) {
	rendered, err := renderChart(t, `options:
  catalogd:
    rbac:
      extraRules:
        - apiGroups: [example.com]
          resources: [configurations]
          resourceNames: [example]
          verbs: [get]
`)
	require.NoError(t, err)

	var role rbacv1.ClusterRole
	require.NoError(t, yaml.Unmarshal([]byte(rendered["olmv1/templates/rbac/clusterrole-catalogd-manager-role.yml"]), &role))
	require.Equal(t, "catalogd-manager-role", role.Name)
	require.Contains(t, role.Rules, rbacv1.PolicyRule{
		APIGroups: []string{"olm.operatorframework.io"},
		Resources: []string{"clustercatalogs/status"},
		Verbs:     []string{"get", "patch", "update"},
	})
	require.Contains(t, role.Rules, rbacv1.PolicyRule{
		APIGroups:     []string{"example.com"},
		Resources:     []string{"configurations"},
		ResourceNames: []string{"example"},
		Verbs:         []string{"get"},
	})
}

func TestObjectControllerMetricsTLS(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options string
		wantTLS bool
	}{
		{name: "disabled", options: "  objectController: {enabled: true}"},
		{name: "existing Secret", options: "  objectController: {enabled: true, metricsTLS: {enabled: true}}", wantTLS: true},
		{name: "cert-manager", options: "  objectController: {enabled: true}\n  certManager: {enabled: true}", wantTLS: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rendered, err := renderChart(t, "options:\n  featureSet: experimental\n"+tc.options)
			require.NoError(t, err)
			var deployment appsv1.Deployment
			require.NoError(t, yaml.Unmarshal([]byte(rendered["olmv1/templates/deployment-olmv1-system-object-controller-controller-manager.yml"]), &deployment))
			var policy networkingv1.NetworkPolicy
			require.NoError(t, yaml.Unmarshal([]byte(rendered["olmv1/templates/networkpolicy/networkpolicy-olmv1-system-object-controller-controller-manager.yml"]), &policy))

			pod := deployment.Spec.Template.Spec
			require.Len(t, pod.Containers, 1)
			manager := pod.Containers[0]
			if !tc.wantTLS {
				require.NotContains(t, manager.Args, "--metrics-bind-address=:8443")
				require.Empty(t, pod.Volumes)
				require.Empty(t, manager.VolumeMounts)
				require.Empty(t, policy.Spec.Ingress)
				return
			}
			require.Subset(t, manager.Args, []string{"--metrics-bind-address=:8443", "--tls-cert=/var/certs/tls.crt", "--tls-key=/var/certs/tls.key"})
			require.Equal(t, []corev1.VolumeMount{{Name: "object-controller-certs", MountPath: "/var/certs", ReadOnly: true}}, manager.VolumeMounts)
			require.Equal(t, []corev1.Volume{{
				Name: "object-controller-certs",
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{SecretName: "object-controller-cert"},
				},
			}}, pod.Volumes)
			require.Equal(t, []networkingv1.NetworkPolicyIngressRule{{
				Ports: []networkingv1.NetworkPolicyPort{{Port: ptr.To(intstr.FromInt(8443)), Protocol: ptr.To(corev1.ProtocolTCP)}},
			}}, policy.Spec.Ingress)
		})
	}
}

func TestObjectControllerEnabledWithoutOperatorController(t *testing.T) {
	for _, tc := range []struct {
		name    string
		values  string
		enabled bool
	}{
		{name: "missing operator-controller", values: `options: {featureSet: experimental, objectController: {enabled: null}}`},
		{name: "null operator-controller", values: `options: {featureSet: experimental, objectController: {enabled: null}, operatorController: null}`},
		{name: "standalone without operator-controller", values: `options: {featureSet: experimental, objectController: {enabled: true}}`, enabled: true},
		{name: "standalone with null operator-controller", values: `options: {featureSet: experimental, objectController: {enabled: true}, operatorController: null}`, enabled: true},
		{name: "missing features", values: `options: {featureSet: experimental, objectController: {enabled: null}, operatorController: {enabled: true}}`},
		{name: "null features", values: `options: {featureSet: experimental, objectController: {enabled: null}, operatorController: {enabled: true, features: null}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch, err := loader.Load("../../../helm/olmv1")
			require.NoError(t, err)
			values, err := chartutil.ReadValues([]byte(tc.values))
			require.NoError(t, err)
			var helpers *chart.File
			for _, template := range ch.Templates {
				if template.Name == "templates/_helpers.tpl" {
					helpers = template
					break
				}
			}
			require.NotNil(t, helpers)
			ch.Templates = []*chart.File{
				helpers,
				{Name: "templates/enabled", Data: []byte(`{{ include "objectController.enabled" . }}`)},
			}
			rendered, err := engine.Render(ch, chartutil.Values{"Values": values})
			require.NoError(t, err)
			require.Equal(t, tc.enabled, rendered["olmv1/templates/enabled"] == "true")
		})
	}
}

func TestObjectControllerPodDisruptionBudget(t *testing.T) {
	for _, tc := range []struct {
		name               string
		values             string
		wantMinAvailable   *intstr.IntOrString
		wantMaxUnavailable *intstr.IntOrString
		disabled           bool
	}{
		{name: "default minimum", values: `{}`, wantMinAvailable: ptr.To(intstr.FromInt32(1))},
		{name: "maximum overrides default minimum", values: `{maxUnavailable: 1}`, wantMaxUnavailable: ptr.To(intstr.FromInt32(1))},
		{name: "zero maximum", values: `{maxUnavailable: 0}`, wantMaxUnavailable: ptr.To(intstr.FromInt32(0))},
		{name: "percentage maximum", values: `{maxUnavailable: "50%"}`, wantMaxUnavailable: ptr.To(intstr.FromString("50%"))},
		{name: "zero minimum", values: `{minAvailable: 0}`, wantMinAvailable: ptr.To(intstr.FromInt32(0))},
		{name: "percentage minimum", values: `{minAvailable: "50%"}`, wantMinAvailable: ptr.To(intstr.FromString("50%"))},
		{name: "null maximum preserves minimum", values: `{maxUnavailable: null}`, wantMinAvailable: ptr.To(intstr.FromInt32(1))},
		{name: "null minimum with maximum", values: `{minAvailable: null, maxUnavailable: 1}`, wantMaxUnavailable: ptr.To(intstr.FromInt32(1))},
		{name: "disabled", values: `{enabled: false}`, disabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rendered, err := renderChart(t, `options: {featureSet: experimental, objectController: {enabled: true, podDisruptionBudget: `+tc.values+`}}`)
			require.NoError(t, err)
			content := rendered["olmv1/templates/poddisruptionbudget-olmv1-system-object-controller.yml"]
			if tc.disabled {
				require.Empty(t, strings.TrimSpace(content))
				return
			}
			var budget policyv1.PodDisruptionBudget
			require.NoError(t, yaml.NewYAMLOrJSONDecoder(strings.NewReader(content), 4096).Decode(&budget))
			require.Equal(t, "object-controller-controller-manager", budget.Name)
			require.Equal(t, tc.wantMinAvailable, budget.Spec.MinAvailable)
			require.Equal(t, tc.wantMaxUnavailable, budget.Spec.MaxUnavailable)
		})
	}
}

func renderChart(t *testing.T, valuesYAML string) (map[string]string, error) {
	t.Helper()
	chart, err := loader.Load("../../../helm/olmv1")
	require.NoError(t, err)
	values, err := chartutil.ReadValues([]byte(valuesYAML))
	require.NoError(t, err)
	renderValues, err := chartutil.ToRenderValues(chart, values, chartutil.ReleaseOptions{Name: "olmv1"}, nil)
	require.NoError(t, err)
	return engine.Render(chart, renderValues)
}
