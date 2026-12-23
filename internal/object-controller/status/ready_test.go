package status

import (
	"testing"

	"github.com/stretchr/testify/assert"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
)

func TestDeriveReadyCondition(t *testing.T) {
	collidingDetail := func(name string) ocv1.ObjectStatus { return cmEntry(name, colliding) }
	probeFailedDetail := func(name string) ocv1.ObjectStatus { return cmEntry(name, failingProbe()) }
	const collisionMsgPhaseB = "Cannot take ownership of 2 object(s) in phase \"b\" because they are owned by another controller or already exist. Remove the conflicting owner or object, or create a new ClusterObjectSet with a more permissive collisionProtection setting."
	const collisionMsgPhaseA = "Cannot take ownership of 1 object(s) in phase \"a\" because they are owned by another controller or already exist. Remove the conflicting owner or object, or create a new ClusterObjectSet with a more permissive collisionProtection setting."

	for _, tc := range []struct {
		name   string
		phases []ocv1.ObservedPhase
		want   ReadyOutcome
	}{
		{
			name:   "all phases Ready",
			phases: []ocv1.ObservedPhase{{Name: "a", Status: ocv1.PhaseStatusReady}, {Name: "b", Status: ocv1.PhaseStatusReady}},
			want:   ReadyOutcome{Ready: true, Reason: ocv1.ClusterObjectSetReasonAllObjectsReady, Message: "All objects are at the desired state"},
		},
		{
			name: "recoverable phase validation failure reports PreconditionsNotMet",
			phases: []ocv1.ObservedPhase{
				{Name: "a", Status: ocv1.PhaseStatusReady},
				{Name: "b", Status: ocv1.PhaseStatusPreconditionsNotMet, Message: "rbac"},
			},
			want: ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonPreconditionsNotMet, Message: "A preflight check rejected phase \"b\": rbac.", Retry: true},
		},
		{
			name: "recoverable object validation failure includes actionable detail",
			phases: []ocv1.ObservedPhase{{
				Name: "resources", Status: ocv1.PhaseStatusPreconditionsNotMet, Message: "Preflight validation failed for 1 object.",
				ObjectDetails: []ocv1.ObjectStatus{{
					Object:           ocv1.ObjectReference{APIVersion: "v1", Kind: "ConfigMap", Namespace: "cos-preconditions-demo-missing", Name: "demo-config"},
					ValidationErrors: []string{`namespaces "cos-preconditions-demo-missing" not found`},
				}},
			}},
			want: ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonPreconditionsNotMet, Message: `A preflight check rejected phase "resources": ConfigMap cos-preconditions-demo-missing/demo-config: namespaces "cos-preconditions-demo-missing" not found.`, Retry: true},
		},
		{
			name:   "permanent phase validation failure reports InvalidSpecification",
			phases: []ocv1.ObservedPhase{{Name: "a", Status: ocv1.PhaseStatusInvalidSpecification, Message: "bad"}},
			want:   ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonInvalidSpecification, Message: "A preflight check rejected phase \"a\": bad.", Retry: true},
		},
		{
			name: "cluster-scoped validation failure names the object without a namespace separator",
			phases: []ocv1.ObservedPhase{{
				Name: "ns", Status: ocv1.PhaseStatusInvalidSpecification,
				ObjectDetails: []ocv1.ObjectStatus{{
					Object:           ocv1.ObjectReference{APIVersion: "v1", Kind: "Namespace", Name: "demo"},
					ValidationErrors: []string{"invalid label"},
				}},
			}},
			want: ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonInvalidSpecification, Message: `A preflight check rejected phase "ns": Namespace demo: invalid label.`, Retry: true},
		},
		{
			name: "collision in a later phase reports ObjectCollision naming that phase",
			phases: []ocv1.ObservedPhase{
				{Name: "a", Status: ocv1.PhaseStatusReady},
				{Name: "b", Status: ocv1.PhaseStatusObjectCollision, ObjectDetails: []ocv1.ObjectStatus{collidingDetail("cm-1"), collidingDetail("cm-2")}},
			},
			want: ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonObjectCollision, Message: collisionMsgPhaseB, Retry: true},
		},
		{
			name: "the first blocking phase decides the outcome",
			phases: []ocv1.ObservedPhase{
				{Name: "a", Status: ocv1.PhaseStatusObjectCollision, ObjectDetails: []ocv1.ObjectStatus{collidingDetail("cm-1")}},
				{Name: "b", Status: ocv1.PhaseStatusInvalidSpecification, Message: "bad"},
			},
			want: ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonObjectCollision, Message: collisionMsgPhaseA, Retry: true},
		},
		{
			name:   "any Superseded phase reports Superseded",
			phases: []ocv1.ObservedPhase{{Name: "a", Status: ocv1.PhaseStatusSuperseded}, {Name: "b", Status: ocv1.PhaseStatusStabilizing}},
			want:   ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonSuperseded, Message: "Object(s) have been adopted by a newer revision of the object set."},
		},
		{
			name: "objects with probe diagnostics are counted as not ready",
			phases: []ocv1.ObservedPhase{
				{Name: "a", Status: ocv1.PhaseStatusStabilizing, ObjectDetails: []ocv1.ObjectStatus{probeFailedDetail("cm-1")}},
				{Name: "b", Status: ocv1.PhaseStatusPending},
			},
			want: ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonObjectsNotReady, Message: "1 object(s) are not yet ready."},
		},
		{
			name: "superseded objects without failing probes are not counted as not ready",
			phases: []ocv1.ObservedPhase{{Name: "a", Status: ocv1.PhaseStatusStabilizing, ObjectDetails: []ocv1.ObjectStatus{
				cmEntry("cm-1", superseded),
				cmEntry("cm-2", failingProbe("not ready")),
			}}},
			want: ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonObjectsNotReady, Message: "1 object(s) are not yet ready."},
		},
		{
			name: "only colliding objects are counted in the collision message",
			phases: []ocv1.ObservedPhase{{Name: "b", Status: ocv1.PhaseStatusObjectCollision, ObjectDetails: []ocv1.ObjectStatus{
				cmEntry("cm-1", colliding),
				cmEntry("cm-2", colliding),
				cmEntry("cm-3", superseded),
			}}},
			want: ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonObjectCollision, Message: collisionMsgPhaseB, Retry: true},
		},
		{
			name:   "pending phase without details reports the generic not-ready message",
			phases: []ocv1.ObservedPhase{{Name: "a", Status: ocv1.PhaseStatusPending}},
			want:   ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonObjectsNotReady, Message: "Objects are not yet ready."},
		},
		{
			name:   "unevaluated phase is not ready",
			phases: []ocv1.ObservedPhase{{Name: "a", Status: ocv1.PhaseStatusUnknown}},
			want:   ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonObjectsNotReady, Message: "Objects are not yet ready."},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, DeriveReadyCondition(tc.phases))
		})
	}
}
