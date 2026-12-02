package controllers_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apimachineryruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	"pkg.package-operator.run/boxcutter/machinery"
	machinerytypes "pkg.package-operator.run/boxcutter/machinery/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
	"github.com/operator-framework/operator-controller/internal/object-controller/controllers"
	"github.com/operator-framework/operator-controller/internal/shared/labels"
	"github.com/operator-framework/operator-controller/internal/testutil"
)

func newSchemeWithCoreV1(t *testing.T) *apimachineryruntime.Scheme {
	t.Helper()
	sch := apimachineryruntime.NewScheme()
	require.NoError(t, ocv1.AddToScheme(sch))
	require.NoError(t, corev1.AddToScheme(sch))
	return sch
}

func TestResolveSecretRef_PlainJSON(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	testScheme := newSchemeWithCoreV1(t)

	cmObj := map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]interface{}{
			"name":      "test-cm",
			"namespace": "default",
		},
	}
	cmData, err := json.Marshal(cmObj)
	require.NoError(t, err)

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-secret",
			Namespace: "olmv1-system",
		},
		Immutable: ptr.To(true),
		Data: map[string][]byte{
			"my-key": cmData,
		},
	}

	cos := newRefTestCOS("ref-plain-1", ocv1.SecretSourceRef{
		Name:      "test-secret",
		Namespace: "olmv1-system",
		Key:       "my-key",
	})

	fakeClient := testutil.WithIndexes(t, fake.NewClientBuilder().WithScheme(testScheme), controllers.SetupIndexes).
		WithObjects(secret, cos).
		WithStatusSubresource(&ocv1.ClusterObjectSet{}).
		Build()

	mockEngine := newMockRevisionEngineWithReconcile(mockCtrl,
		func(_ context.Context, _ machinerytypes.Revision, _ ...machinerytypes.RevisionReconcileOption) (machinery.RevisionResult, error) {
			return newMockRevisionResult(mockCtrl, revisionResultConfig{}), nil
		}, nil,
	)
	reconciler := &controllers.ClusterObjectSetReconciler{
		Client:                fakeClient,
		RevisionEngineFactory: newMockRevisionEngineFactoryWithEngine(mockCtrl, mockEngine, nil),
		TrackingCache:         newMockTrackingCache(mockCtrl, fakeClient, nil),
		Clock:                 clocktesting.NewFakeClock(metav1.Now().Time),
	}

	_, err = reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: cos.Name},
	})
	require.NoError(t, err)
}

func TestResolveSecretRef_GzipCompressed(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	testScheme := newSchemeWithCoreV1(t)

	cmObj := map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]interface{}{
			"name":      "test-cm",
			"namespace": "default",
		},
	}
	cmData, err := json.Marshal(cmObj)
	require.NoError(t, err)

	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	require.NoError(t, err)
	_, err = w.Write(cmData)
	require.NoError(t, err)
	require.NoError(t, w.Close())

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-secret-gz",
			Namespace: "olmv1-system",
		},
		Immutable: ptr.To(true),
		Data: map[string][]byte{
			"my-key": buf.Bytes(),
		},
	}

	cos := newRefTestCOS("ref-gzip-1", ocv1.SecretSourceRef{
		Name:      "test-secret-gz",
		Namespace: "olmv1-system",
		Key:       "my-key",
	})

	fakeClient := testutil.WithIndexes(t, fake.NewClientBuilder().WithScheme(testScheme), controllers.SetupIndexes).
		WithObjects(secret, cos).
		WithStatusSubresource(&ocv1.ClusterObjectSet{}).
		Build()

	mockEngine := newMockRevisionEngineWithReconcile(mockCtrl,
		func(_ context.Context, _ machinerytypes.Revision, _ ...machinerytypes.RevisionReconcileOption) (machinery.RevisionResult, error) {
			return newMockRevisionResult(mockCtrl, revisionResultConfig{}), nil
		}, nil,
	)
	reconciler := &controllers.ClusterObjectSetReconciler{
		Client:                fakeClient,
		RevisionEngineFactory: newMockRevisionEngineFactoryWithEngine(mockCtrl, mockEngine, nil),
		TrackingCache:         newMockTrackingCache(mockCtrl, fakeClient, nil),
		Clock:                 clocktesting.NewFakeClock(metav1.Now().Time),
	}

	_, err = reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: cos.Name},
	})
	require.NoError(t, err)
}

func TestResolveSecretRef_SecretNotFound(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	testScheme := newSchemeWithCoreV1(t)

	cos := newRefTestCOS("ref-notfound-1", ocv1.SecretSourceRef{
		Name:      "nonexistent-secret",
		Namespace: "olmv1-system",
		Key:       "my-key",
	})

	fakeClient := testutil.WithIndexes(t, fake.NewClientBuilder().WithScheme(testScheme), controllers.SetupIndexes).
		WithObjects(cos).
		WithStatusSubresource(&ocv1.ClusterObjectSet{}).
		Build()

	reconciler := &controllers.ClusterObjectSetReconciler{
		Client:                fakeClient,
		RevisionEngineFactory: newMockRevisionEngineFactoryWithEngine(mockCtrl, newNoopMockRevisionEngine(mockCtrl), nil),
		TrackingCache:         newMockTrackingCache(mockCtrl, fakeClient, nil),
		Clock:                 clocktesting.NewFakeClock(metav1.Now().Time),
	}

	// A missing referenced Secret is an unmet precondition: no error is returned, and Ready
	// reports PreconditionsNotMet (retried until the Secret is created).
	result, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: cos.Name},
	})
	require.NoError(t, err)
	assert.Equal(t, ctrl.Result{RequeueAfter: 10 * time.Second}, result)

	updated := &ocv1.ClusterObjectSet{}
	require.NoError(t, fakeClient.Get(context.Background(), client.ObjectKey{Name: cos.Name}, updated))
	cond := meta.FindStatusCondition(updated.Status.Conditions, ocv1.ClusterObjectSetTypeReady)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, ocv1.ClusterObjectSetReasonPreconditionsNotMet, cond.Reason)
	assert.Contains(t, cond.Message, "olmv1-system/nonexistent-secret")
}

func TestResolveSecretRef_KeyNotFound(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	testScheme := newSchemeWithCoreV1(t)

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-secret-nokey",
			Namespace: "olmv1-system",
		},
		Immutable: ptr.To(true),
		Data: map[string][]byte{
			"other-key": []byte("{}"),
		},
	}

	cos := newRefTestCOS("ref-nokey-1", ocv1.SecretSourceRef{
		Name:      "test-secret-nokey",
		Namespace: "olmv1-system",
		Key:       "missing-key",
	})

	fakeClient := testutil.WithIndexes(t, fake.NewClientBuilder().WithScheme(testScheme), controllers.SetupIndexes).
		WithObjects(secret, cos).
		WithStatusSubresource(&ocv1.ClusterObjectSet{}).
		Build()

	reconciler := &controllers.ClusterObjectSetReconciler{
		Client:                fakeClient,
		RevisionEngineFactory: newMockRevisionEngineFactoryWithEngine(mockCtrl, newNoopMockRevisionEngine(mockCtrl), nil),
		TrackingCache:         newMockTrackingCache(mockCtrl, fakeClient, nil),
		Clock:                 clocktesting.NewFakeClock(metav1.Now().Time),
	}

	// A missing key in an (immutable) referenced Secret is a referenced-content problem:
	// no error is returned, and Ready reports PreconditionsNotMet (retried until the Secret is fixed).
	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: cos.Name},
	})
	require.NoError(t, err)

	updated := &ocv1.ClusterObjectSet{}
	require.NoError(t, fakeClient.Get(context.Background(), client.ObjectKey{Name: cos.Name}, updated))
	cond := meta.FindStatusCondition(updated.Status.Conditions, ocv1.ClusterObjectSetTypeReady)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, ocv1.ClusterObjectSetReasonPreconditionsNotMet, cond.Reason)
	assert.Contains(t, cond.Message, "key")
}

func TestResolveSecretRef_InvalidJSON(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	testScheme := newSchemeWithCoreV1(t)

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-secret-invalid",
			Namespace: "olmv1-system",
		},
		Immutable: ptr.To(true),
		Data: map[string][]byte{
			"my-key": []byte("not-valid-json"),
		},
	}

	cos := newRefTestCOS("ref-invalid-1", ocv1.SecretSourceRef{
		Name:      "test-secret-invalid",
		Namespace: "olmv1-system",
		Key:       "my-key",
	})

	fakeClient := testutil.WithIndexes(t, fake.NewClientBuilder().WithScheme(testScheme), controllers.SetupIndexes).
		WithObjects(secret, cos).
		WithStatusSubresource(&ocv1.ClusterObjectSet{}).
		Build()

	reconciler := &controllers.ClusterObjectSetReconciler{
		Client:                fakeClient,
		RevisionEngineFactory: newMockRevisionEngineFactoryWithEngine(mockCtrl, newNoopMockRevisionEngine(mockCtrl), nil),
		TrackingCache:         newMockTrackingCache(mockCtrl, fakeClient, nil),
		Clock:                 clocktesting.NewFakeClock(metav1.Now().Time),
	}

	// A malformed referenced manifest is a referenced-content problem: no error is returned,
	// and Ready reports PreconditionsNotMet (retried until the Secret content is fixed).
	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: cos.Name},
	})
	require.NoError(t, err)

	updated := &ocv1.ClusterObjectSet{}
	require.NoError(t, fakeClient.Get(context.Background(), client.ObjectKey{Name: cos.Name}, updated))
	cond := meta.FindStatusCondition(updated.Status.Conditions, ocv1.ClusterObjectSetTypeReady)
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, ocv1.ClusterObjectSetReasonPreconditionsNotMet, cond.Reason)
	assert.Contains(t, cond.Message, "unmarshal")
}

func newRefTestCOS(name string, ref ocv1.SecretSourceRef) *ocv1.ClusterObjectSet {
	cos := &ocv1.ClusterObjectSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			UID:  types.UID(name),
			Labels: map[string]string{
				labels.OwnerNameKey: "test-ext",
			},
		},
		Spec: ocv1.ClusterObjectSetSpec{
			Group:          "ref-test",
			LifecycleState: ocv1.ClusterObjectSetLifecycleStateActive,
			Revision:       1,
			ClusterObjectSetContent: ocv1.ClusterObjectSetContent{
				CollisionProtection: ocv1.CollisionProtectionPrevent,
				Phases: []ocv1.ClusterObjectSetPhase{
					{
						Name: "deploy",
						Objects: []ocv1.ClusterObjectSetObject{
							{
								Type:      ocv1.ObjectTypeSecretReference,
								SecretRef: ref,
							},
						},
					},
				},
			},
		},
	}
	cos.SetGroupVersionKind(ocv1.GroupVersion.WithKind("ClusterObjectSet"))
	return cos
}
