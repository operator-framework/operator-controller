package v1

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestValidate(t *testing.T) {
	type args struct {
		object         any
		skipDefaulting bool
	}
	type want struct {
		valid bool
		// errContains is the substring expected in the invalid-create error.
		// Required for every case with valid: false.
		errContains string
	}
	type testCase struct {
		args args
		want want
	}
	defaultExtensionSpec := func(s *ClusterExtensionSpec) *ClusterExtensionSpec {
		s.Namespace = "ns"
		s.Source = SourceConfig{
			SourceType: SourceTypeCatalog,
			Catalog: &CatalogFilter{
				PackageName: "test",
			},
		}
		return s
	}
	defaultDeploymentSpec := func(s *ClusterObjectDeploymentSpec) *ClusterObjectDeploymentSpec {
		s.Template.Spec.CollisionProtection = CollisionProtectionPrevent
		s.Template.Spec.Phases = []ClusterObjectSetPhase{
			{Name: "deploy", Objects: []ClusterObjectSetObject{{Type: ObjectTypeInlineManifest, InlineManifest: configMap()}}},
		}
		return s
	}
	manyEntries := func(n int) map[string]string {
		m := make(map[string]string, n)
		for j := 0; j < n; j++ {
			m[fmt.Sprintf("k%d", j)] = "v"
		}
		return m
	}
	objectSetWithInlineManifest := func(group string, m unstructured.Unstructured) ClusterObjectSetSpec {
		return ClusterObjectSetSpec{
			Group:          group,
			Revision:       1,
			LifecycleState: ClusterObjectSetLifecycleStateActive,
			ClusterObjectSetContent: ClusterObjectSetContent{
				CollisionProtection: CollisionProtectionPrevent,
				Phases: []ClusterObjectSetPhase{{Name: "deploy", Objects: []ClusterObjectSetObject{
					{Type: ObjectTypeInlineManifest, InlineManifest: m},
				}}},
			},
		}
	}
	c := newClient(t)
	i := 0

	for name, tc := range map[string]testCase{
		"ClusterExtension: invalid progress deadline < 10": {
			args: args{
				object: ClusterExtensionSpec{
					ProgressDeadlineMinutes: 9,
				},
			},
			want: want{valid: false, errContains: "spec.progressDeadlineMinutes"},
		},
		"ClusterExtension: valid progress deadline = 10": {
			args: args{
				object: ClusterExtensionSpec{
					ProgressDeadlineMinutes: 10,
				},
			},
			want: want{valid: true},
		},
		"ClusterExtension: valid progress deadline = 360": {
			args: args{
				object: ClusterExtensionSpec{
					ProgressDeadlineMinutes: 360,
				},
			},
			want: want{valid: true},
		},
		"ClusterExtension: valid progress deadline = 720": {
			args: args{
				object: ClusterExtensionSpec{
					ProgressDeadlineMinutes: 720,
				},
			},
			want: want{valid: true},
		},
		"ClusterExtension: invalid progress deadline > 720": {
			args: args{
				object: ClusterExtensionSpec{
					ProgressDeadlineMinutes: 721,
				},
			},
			want: want{valid: false, errContains: "spec.progressDeadlineMinutes"},
		},
		"ClusterExtension: no progress deadline set": {
			args: args{
				object: ClusterExtensionSpec{},
			},
			want: want{valid: true},
		},
		"ClusterObjectDeployment: valid progress deadline = 1": {
			args: args{
				object: ClusterObjectDeploymentSpec{
					ProgressDeadlineMinutes: 1,
				},
			},
			want: want{valid: true},
		},
		"ClusterObjectDeployment: valid progress deadline = 10": {
			args: args{
				object: ClusterObjectDeploymentSpec{
					ProgressDeadlineMinutes: 10,
				},
			},
			want: want{valid: true},
		},
		"ClusterObjectDeployment: valid progress deadline = 720": {
			args: args{
				object: ClusterObjectDeploymentSpec{
					ProgressDeadlineMinutes: 720,
				},
			},
			want: want{valid: true},
		},
		"ClusterObjectDeployment: invalid progress deadline > 720": {
			args: args{
				object: ClusterObjectDeploymentSpec{
					ProgressDeadlineMinutes: 721,
				},
			},
			want: want{valid: false, errContains: "spec.progressDeadlineMinutes"},
		},
		"ClusterObjectDeployment: no progress deadline set": {
			args: args{
				object: ClusterObjectDeploymentSpec{},
			},
			want: want{valid: true},
		},
		"ClusterObjectDeployment: valid template metadata": {
			args: args{
				object: ClusterObjectDeploymentSpec{
					Template: ClusterObjectDeploymentTemplate{
						Metadata: ClusterObjectDeploymentTemplateMetadata{
							Labels:      map[string]string{"team": "platform"},
							Annotations: map[string]string{"note": "hello"},
						},
					},
				},
			},
			want: want{valid: true},
		},
		"ClusterObjectDeployment: too many template metadata labels": {
			args: args{
				object: ClusterObjectDeploymentSpec{
					Template: ClusterObjectDeploymentTemplate{
						Metadata: ClusterObjectDeploymentTemplateMetadata{
							Labels: manyEntries(33),
						},
					},
				},
			},
			want: want{valid: false, errContains: "spec.template.metadata.labels"},
		},
		"ClusterObjectSet: valid inline manifest": {
			args: args{object: objectSetWithInlineManifest("cos-im-valid", configMap())},
			want: want{valid: true},
		},
		"ClusterObjectSet: inline manifest missing metadata.name": {
			args: args{object: objectSetWithInlineManifest("cos-im-noname", unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata":   map[string]interface{}{},
			}})},
			want: want{valid: false, errContains: "metadata.name is required"},
		},
		"ClusterObjectSet: inline manifest empty metadata.name": {
			args: args{object: objectSetWithInlineManifest("cos-im-emptyname", unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata":   map[string]interface{}{"name": ""},
			}})},
			want: want{valid: false, errContains: "metadata.name is required"},
		},
		"ClusterObjectSet: inline manifest empty apiVersion": {
			args: args{object: objectSetWithInlineManifest("cos-im-noapiversion", unstructured.Unstructured{Object: map[string]interface{}{
				"apiVersion": "",
				"kind":       "ConfigMap",
				"metadata":   map[string]interface{}{"name": "test-cm"},
			}})},
			want: want{valid: false, errContains: "apiVersion and kind must be non-empty"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var obj client.Object
			switch s := tc.args.object.(type) {
			case ClusterExtensionSpec:
				ce := &ClusterExtension{
					ObjectMeta: metav1.ObjectMeta{
						Name: fmt.Sprintf("ce-%d", i),
					},
					Spec: s,
				}
				if !tc.args.skipDefaulting {
					defaultExtensionSpec(&ce.Spec)
				}
				obj = ce
			case ClusterObjectSetSpec:
				cos := &ClusterObjectSet{
					ObjectMeta: metav1.ObjectMeta{
						Name: fmt.Sprintf("%s-%d", s.Group, s.Revision),
					},
					Spec: s,
				}
				obj = cos
			case ClusterObjectDeploymentSpec:
				cod := &ClusterObjectDeployment{
					ObjectMeta: metav1.ObjectMeta{
						Name: fmt.Sprintf("cod-%d", i),
					},
					Spec: s,
				}
				if !tc.args.skipDefaulting {
					defaultDeploymentSpec(&cod.Spec)
				}
				obj = cod
			default:
				t.Fatalf("unknown type %T", s)
			}
			i++
			err := c.Create(t.Context(), obj)
			if tc.want.valid && err != nil {
				t.Fatal("expected create to succeed, but got:", err)
			}
			if !tc.want.valid {
				require.True(t, errors.IsInvalid(err), "%v", err)
				require.NotEmpty(t, tc.want.errContains, "invalid cases must specify want.errContains")
				require.ErrorContains(t, err, tc.want.errContains)
			}
		})
	}
}

// newRevisionHistoryLimitCOD returns a minimal valid ClusterObjectDeployment with
// the given revisionHistoryLimit (nil to leave it unset).
func newRevisionHistoryLimitCOD(name string, limit *int32) *ClusterObjectDeployment {
	return &ClusterObjectDeployment{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: ClusterObjectDeploymentSpec{
			RevisionHistoryLimit: limit,
			Template: ClusterObjectDeploymentTemplate{
				Spec: ClusterObjectDeploymentTemplateSpec{
					ClusterObjectSetContent: ClusterObjectSetContent{
						CollisionProtection: CollisionProtectionPrevent,
						Phases: []ClusterObjectSetPhase{
							{Name: "deploy", Objects: []ClusterObjectSetObject{{Type: ObjectTypeInlineManifest, InlineManifest: configMap()}}},
						},
					},
				},
			},
		},
	}
}

func TestClusterObjectDeploymentRevisionHistoryLimitBounds(t *testing.T) {
	c := newClient(t)

	for name, tc := range map[string]struct {
		limit *int32
		valid bool
	}{
		"below minimum is rejected": {limit: ptr.To(int32(-1)), valid: false},
		"minimum of zero is valid":  {limit: ptr.To(int32(0)), valid: true},
		"maximum of fifty is valid": {limit: ptr.To(int32(50)), valid: true},
		"above maximum is rejected": {limit: ptr.To(int32(51)), valid: false},
	} {
		t.Run(name, func(t *testing.T) {
			cod := newRevisionHistoryLimitCOD("cod-rhl-"+strings.ReplaceAll(name, " ", "-"), tc.limit)
			err := c.Create(t.Context(), cod)
			if tc.valid {
				require.NoError(t, err)
			} else {
				require.True(t, errors.IsInvalid(err), "expected create to fail as invalid, but got: %v", err)
			}
		})
	}
}

func TestClusterObjectDeploymentRevisionHistoryLimitDefault(t *testing.T) {
	c := newClient(t)

	cod := newRevisionHistoryLimitCOD("cod-rhl-default", nil)
	require.NoError(t, c.Create(t.Context(), cod))

	require.NotNil(t, cod.Spec.RevisionHistoryLimit, "revisionHistoryLimit should be defaulted on create when unset")
	require.Equal(t, int32(5), *cod.Spec.RevisionHistoryLimit, "unset revisionHistoryLimit should default to 5")
}

func TestClusterObjectSetCompletedAtImmutable(t *testing.T) {
	c := newClient(t)

	cos := &ClusterObjectSet{
		ObjectMeta: metav1.ObjectMeta{Name: "cos-completedat-immutable-1"},
		Spec: ClusterObjectSetSpec{
			Group:          "cos-completedat-immutable",
			Revision:       1,
			LifecycleState: ClusterObjectSetLifecycleStateActive,
			ClusterObjectSetContent: ClusterObjectSetContent{
				CollisionProtection: CollisionProtectionPrevent,
				Phases:              []ClusterObjectSetPhase{{Name: "deploy", Objects: []ClusterObjectSetObject{}}},
			},
		},
	}
	require.NoError(t, c.Create(t.Context(), cos))

	firstReady := metav1.NewTime(time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC))
	laterReady := metav1.NewTime(time.Date(2023, 6, 15, 12, 0, 0, 0, time.UTC))

	// completedAt may be set once, from empty.
	cos.Status.CompletedAt = firstReady
	require.NoError(t, c.Status().Update(t.Context(), cos))

	// Re-applying the same value must be allowed.
	cos.Status.CompletedAt = firstReady
	require.NoError(t, c.Status().Update(t.Context(), cos))

	// Changing the value once set must be rejected.
	cos.Status.CompletedAt = laterReady
	err := c.Status().Update(t.Context(), cos)
	require.True(t, errors.IsInvalid(err), "expected update to fail as invalid, but got: %v", err)
}

func TestClusterObjectSetCompletedAtCannotBeRemoved(t *testing.T) {
	c := newClient(t)

	cos := &ClusterObjectSet{
		ObjectMeta: metav1.ObjectMeta{Name: "cos-completedat-noremove-1"},
		Spec: ClusterObjectSetSpec{
			Group:          "cos-completedat-noremove",
			Revision:       1,
			LifecycleState: ClusterObjectSetLifecycleStateActive,
			ClusterObjectSetContent: ClusterObjectSetContent{
				CollisionProtection: CollisionProtectionPrevent,
				Phases:              []ClusterObjectSetPhase{{Name: "deploy", Objects: []ClusterObjectSetObject{}}},
			},
		},
	}
	require.NoError(t, c.Create(t.Context(), cos))

	// Set completedAt once.
	cos.Status.CompletedAt = metav1.NewTime(time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, c.Status().Update(t.Context(), cos))

	// Removing completedAt once set must be rejected. The field-level transition
	// rule is skipped when the field is absent from the update, so a parent-level
	// rule must reject its removal.
	cos.Status.CompletedAt = metav1.Time{}
	err := c.Status().Update(t.Context(), cos)
	require.True(t, errors.IsInvalid(err), "expected removal to fail as invalid, but got: %v", err)
}

func TestClusterObjectSetDigestImmutable(t *testing.T) {
	c := newClient(t)

	cos := &ClusterObjectSet{
		ObjectMeta: metav1.ObjectMeta{Name: "cos-digest-immutable-1"},
		Spec: ClusterObjectSetSpec{
			Group:          "cos-digest-immutable",
			Revision:       1,
			LifecycleState: ClusterObjectSetLifecycleStateActive,
			ClusterObjectSetContent: ClusterObjectSetContent{
				CollisionProtection: CollisionProtectionPrevent,
				Phases:              []ClusterObjectSetPhase{{Name: "deploy", Objects: []ClusterObjectSetObject{}}},
			},
		},
	}
	require.NoError(t, c.Create(t.Context(), cos))

	// A phase digest may be set once, from empty.
	cos.Status.ObservedPhases = []ObservedPhase{
		{
			Name:               "deploy",
			Digest:             "sha256:abc123",
			Status:             PhaseStatusReady,
			LastTransitionTime: metav1.Now(),
		},
	}
	require.NoError(t, c.Status().Update(t.Context(), cos))

	// Re-applying the same digest must be allowed.
	cos.Status.ObservedPhases[0].Digest = "sha256:abc123"
	require.NoError(t, c.Status().Update(t.Context(), cos))

	// Changing the digest once set must be rejected.
	cos.Status.ObservedPhases[0].Digest = "sha256:def456"
	err := c.Status().Update(t.Context(), cos)
	require.True(t, errors.IsInvalid(err), "expected update to fail as invalid, but got: %v", err)
}

func TestClusterObjectSetObservedPhaseValidation(t *testing.T) {
	c := newClient(t)

	cmRef := func() ObjectReference {
		return ObjectReference{APIVersion: "v1", Kind: "ConfigMap", Namespace: "ns", Name: "cm"}
	}
	withEntry := func(entry ObjectStatus) ObservedPhase {
		return ObservedPhase{Status: PhaseStatusStabilizing, ObjectDetails: []ObjectStatus{entry}}
	}

	for _, tc := range []struct {
		name             string
		cosName          string
		phase            ObservedPhase
		validationErrors []string // Sent explicitly, including an empty list.
		wantInvalid      string
	}{
		{
			name:    "entry with probes and ownership is valid",
			cosName: "cos-phase-valid-1",
			phase: withEntry(ObjectStatus{
				Object:       cmRef(),
				ProbeResults: []ObjectProbeResult{{Type: "Progress", Status: ObjectProbeResultStatusFalse, Messages: []string{"m"}}},
				Ownership:    ObjectOwnershipSuperseded,
			}),
		},
		{
			name:    "entry awaiting deletion is valid",
			cosName: "cos-phase-deletion-1",
			phase:   withEntry(ObjectStatus{Object: cmRef(), Deletion: ObjectDeletionAwaitingDeletion}),
		},
		{
			name:             "entry with only validation errors is valid",
			cosName:          "cos-phase-validation-1",
			phase:            withEntry(ObjectStatus{Object: cmRef()}),
			validationErrors: []string{"namespace missing"},
		},
		{
			name:             "empty validation errors list is rejected",
			cosName:          "cos-phase-empty-errors-1",
			phase:            withEntry(ObjectStatus{Object: cmRef()}),
			validationErrors: []string{},
			wantInvalid:      "at least 1 items",
		},
		{
			name:             "oversized validation errors list is rejected",
			cosName:          "cos-phase-many-errors-1",
			phase:            withEntry(ObjectStatus{Object: cmRef()}),
			validationErrors: strings.Fields(strings.Repeat("error ", 19)),
			wantInvalid:      "at most 18 items",
		},
		{
			name:    "ObjectCollision status is valid",
			cosName: "cos-phase-collision-1",
			phase:   ObservedPhase{Status: PhaseStatusObjectCollision},
		},
		{
			name:        "Reconciling status is rejected",
			cosName:     "cos-phase-reconciling-1",
			phase:       ObservedPhase{Status: PhaseStatus("Reconciling")},
			wantInvalid: "Unsupported value",
		},
		{
			name:        "entry without any per-object detail is rejected",
			cosName:     "cos-phase-empty-1",
			phase:       withEntry(ObjectStatus{Object: cmRef()}),
			wantInvalid: "at least one of probeResults, ownership, deletion, or validationErrors must be set",
		},
		{
			name:    "probe types must be unique",
			cosName: "cos-phase-dupprobe-1",
			phase: withEntry(ObjectStatus{Object: cmRef(), ProbeResults: []ObjectProbeResult{
				{Type: "Progress", Status: ObjectProbeResultStatusFalse},
				{Type: "Progress", Status: ObjectProbeResultStatusUnknown},
			}}),
			wantInvalid: "Duplicate value",
		},
		{
			name:        "passing probe status is rejected",
			cosName:     "cos-phase-probetrue-1",
			phase:       withEntry(ObjectStatus{Object: cmRef(), ProbeResults: []ObjectProbeResult{{Type: "Progress", Status: ObjectProbeResultStatus("True")}}}),
			wantInvalid: "Unsupported value",
		},
		{
			name:        "unknown ownership is rejected",
			cosName:     "cos-phase-badownership-1",
			phase:       withEntry(ObjectStatus{Object: cmRef(), Ownership: ObjectOwnership("Owned")}),
			wantInvalid: "Unsupported value",
		},
		{
			name:    "object apiVersion is required",
			cosName: "cos-phase-noapiversion-1",
			phase: withEntry(ObjectStatus{
				Object:    ObjectReference{Kind: "ConfigMap", Namespace: "ns", Name: "cm"},
				Ownership: ObjectOwnershipColliding,
			}),
			wantInvalid: "apiVersion: Required value",
		},
		{
			name:    "object apiVersion must be a version or group/version",
			cosName: "cos-phase-badapiversion-1",
			phase: withEntry(ObjectStatus{
				Object:    ObjectReference{APIVersion: "Apps/V1", Kind: "Deployment", Namespace: "ns", Name: "d"},
				Ownership: ObjectOwnershipColliding,
			}),
			wantInvalid: "apiVersion must be a version or group/version",
		},
		{
			name:    "object kind is required",
			cosName: "cos-phase-nokind-1",
			phase: withEntry(ObjectStatus{
				Object:    ObjectReference{APIVersion: "v1", Namespace: "ns", Name: "cm"},
				Ownership: ObjectOwnershipColliding,
			}),
			wantInvalid: "kind: Required value",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cos := &ClusterObjectSet{
				ObjectMeta: metav1.ObjectMeta{Name: tc.cosName},
				Spec: ClusterObjectSetSpec{
					Group:          strings.TrimSuffix(tc.cosName, "-1"),
					Revision:       1,
					LifecycleState: ClusterObjectSetLifecycleStateActive,
					ClusterObjectSetContent: ClusterObjectSetContent{
						CollisionProtection: CollisionProtectionPrevent,
						Phases:              []ClusterObjectSetPhase{{Name: "deploy", Objects: []ClusterObjectSetObject{}}},
					},
				},
			}
			require.NoError(t, c.Create(t.Context(), cos))

			phase := tc.phase
			phase.Name = "deploy"
			phase.Digest = "sha256:abc123"
			phase.LastTransitionTime = metav1.Now()
			cos.Status.ObservedPhases = []ObservedPhase{phase}
			var err error
			if tc.validationErrors == nil {
				err = c.Status().Update(t.Context(), cos)
			} else {
				payload, marshalErr := json.Marshal(phase)
				require.NoError(t, marshalErr)
				var raw map[string]any
				require.NoError(t, json.Unmarshal(payload, &raw))
				entries := raw["objectDetails"].([]any)
				entries[0].(map[string]any)["validationErrors"] = tc.validationErrors
				patch, marshalErr := json.Marshal(map[string]any{"status": map[string]any{"observedPhases": []any{raw}}})
				require.NoError(t, marshalErr)
				err = c.Status().Patch(t.Context(), cos, client.RawPatch(types.MergePatchType, patch))
			}
			if tc.wantInvalid == "" {
				require.NoError(t, err)
				return
			}
			require.True(t, errors.IsInvalid(err), "expected update to fail as invalid, but got: %v", err)
			require.ErrorContains(t, err, tc.wantInvalid)
		})
	}
}

func TestClusterObjectSetObservedPhaseCompletedAtCannotBeRemoved(t *testing.T) {
	c := newClient(t)

	cos := &ClusterObjectSet{
		ObjectMeta: metav1.ObjectMeta{Name: "cos-phase-completedat-noremove-1"},
		Spec: ClusterObjectSetSpec{
			Group:          "cos-phase-completedat-noremove",
			Revision:       1,
			LifecycleState: ClusterObjectSetLifecycleStateActive,
			ClusterObjectSetContent: ClusterObjectSetContent{
				CollisionProtection: CollisionProtectionPrevent,
				Phases:              []ClusterObjectSetPhase{{Name: "deploy", Objects: []ClusterObjectSetObject{}}},
			},
		},
	}
	require.NoError(t, c.Create(t.Context(), cos))

	cos.Status.ObservedPhases = []ObservedPhase{{
		Name:               "deploy",
		Digest:             "sha256:abc123",
		Status:             PhaseStatusReady,
		CompletedAt:        metav1.NewTime(time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC)),
		LastTransitionTime: metav1.Now(),
	}}
	require.NoError(t, c.Status().Update(t.Context(), cos))

	cos.Status.ObservedPhases[0].CompletedAt = metav1.Time{}
	err := c.Status().Update(t.Context(), cos)
	require.True(t, errors.IsInvalid(err), "expected removal to fail as invalid, but got: %v", err)
	require.ErrorContains(t, err, "completedAt cannot be removed once set")
}
