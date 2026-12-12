package status

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"pkg.package-operator.run/boxcutter"
	"pkg.package-operator.run/boxcutter/machinery"
	boxcuttertypes "pkg.package-operator.run/boxcutter/machinery/types"
	"pkg.package-operator.run/boxcutter/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
)

func testConfigMap(name string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("ConfigMap"))
	obj.SetNamespace("ns")
	obj.SetName(name)
	return obj
}

func probePass() boxcuttertypes.ProbeResultContainer {
	return boxcuttertypes.ProbeResultContainer{boxcuttertypes.ProgressProbeType: {Status: boxcuttertypes.ProbeStatusTrue}}
}

func probeFail(msgs ...string) boxcuttertypes.ProbeResultContainer {
	return boxcuttertypes.ProbeResultContainer{boxcuttertypes.ProgressProbeType: {Status: boxcuttertypes.ProbeStatusFalse, Messages: msgs}}
}

func probeUnknown() boxcuttertypes.ProbeResultContainer {
	return boxcuttertypes.ProbeResultContainer{boxcuttertypes.ProgressProbeType: {Status: boxcuttertypes.ProbeStatusUnknown}}
}

func cmEntry(name string, mods ...func(*ocv1.ObjectStatus)) ocv1.ObjectStatus {
	entry := ocv1.ObjectStatus{Object: ocv1.ObjectReference{APIVersion: "v1", Kind: "ConfigMap", Namespace: "ns", Name: name}}
	for _, mod := range mods {
		mod(&entry)
	}
	return entry
}

func colliding(o *ocv1.ObjectStatus)        { o.Ownership = ocv1.ObjectOwnershipColliding }
func superseded(o *ocv1.ObjectStatus)       { o.Ownership = ocv1.ObjectOwnershipSuperseded }
func awaitingDeletion(o *ocv1.ObjectStatus) { o.Deletion = ocv1.ObjectDeletionAwaitingDeletion }

func failingProbe(msgs ...string) func(*ocv1.ObjectStatus) {
	return func(o *ocv1.ObjectStatus) {
		o.ProbeResults = append(o.ProbeResults, ocv1.ObjectProbeResult{Type: boxcuttertypes.ProgressProbeType, Status: ocv1.ObjectProbeResultStatusFalse, Messages: msgs})
	}
}

func unknownProbe(o *ocv1.ObjectStatus) {
	o.ProbeResults = append(o.ProbeResults, ocv1.ObjectProbeResult{Type: boxcuttertypes.ProgressProbeType, Status: ocv1.ObjectProbeResultStatusUnknown})
}

func TestUpdateObservedPhasesForReconcile_RevisionValidation(t *testing.T) {
	object := testConfigMap("demo")
	revision := boxcutter.NewRevision("demo-1", 1, []boxcutter.Phase{
		boxcutter.NewPhase("first", []client.Object{object}),
		boxcutter.NewPhase("unaffected", []client.Object{testConfigMap("other")}),
		boxcutter.NewPhase("second", []client.Object{object.DeepCopy()}),
	})
	var duplicateErr *validation.RevisionValidationError
	require.ErrorAs(t, validation.NewRevisionValidator().Validate(t.Context(), revision), &duplicateErr)
	duplicate := cmEntry("demo", func(entry *ocv1.ObjectStatus) {
		entry.ValidationErrors = []string{`This object is declared in more than one phase: "first", "second". Declare it in only one phase.`}
	})
	now := metav1.Now()
	for _, tc := range []struct {
		name           string
		validationErr  *validation.RevisionValidationError
		invalidPhases  map[string][]ocv1.ObjectStatus
		wantMessage    string
		wantPhaseError string
	}{
		{
			name:          "duplicate object invalidates both phases before either runs",
			validationErr: duplicateErr,
			invalidPhases: map[string][]ocv1.ObjectStatus{"first": {duplicate}, "second": {duplicate}},
			wantMessage:   `A preflight check rejected phase "first": ConfigMap ns/demo: This object is declared in more than one phase: "first", "second". Declare it in only one phase.`,
		},
		{
			name: "phase-only static error is reported without object details",
			validationErr: &validation.RevisionValidationError{Phases: []validation.PhaseValidationError{
				{PhaseName: "second", PhaseError: fmt.Errorf("bad phase")},
			}},
			invalidPhases:  map[string][]ocv1.ObjectStatus{"second": nil},
			wantMessage:    `A preflight check rejected phase "second": bad phase.`,
			wantPhaseError: "bad phase",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			objSet := &ocv1.ClusterObjectSet{}
			objSet.Status.ObservedPhases = []ocv1.ObservedPhase{
				{Name: "first", Status: ocv1.PhaseStatusUnknown, Digest: "first-digest"},
				{Name: "unaffected", Status: ocv1.PhaseStatusUnknown, Digest: "unaffected-digest"},
				{Name: "second", Status: ocv1.PhaseStatusUnknown, Digest: "second-digest"},
			}
			objSet.Status.ObjectCounts = zeroObjectCounts()
			*objSet.Status.ObjectCounts.Total = 3
			before := objSet.DeepCopy()
			UpdateObservedPhasesForReconcile(objSet, &fakeRevisionResult{validationError: tc.validationErr}, now)

			require.Equal(t, before.Status.ObjectCounts, objSet.Status.ObjectCounts)
			require.Len(t, objSet.Status.ObservedPhases, len(before.Status.ObservedPhases))
			for i, phase := range objSet.Status.ObservedPhases {
				prior := before.Status.ObservedPhases[i]
				require.Equal(t, prior.Name, phase.Name)
				if details, invalid := tc.invalidPhases[phase.Name]; invalid {
					require.Equal(t, prior.Digest, phase.Digest)
					require.Equal(t, ocv1.PhaseStatusInvalidSpecification, phase.Status)
					require.Equal(t, now, phase.LastTransitionTime)
					require.Equal(t, details, phase.ObjectDetails)
					require.Contains(t, phase.Message, tc.wantPhaseError)
				} else {
					require.Equal(t, prior, phase)
				}
			}
			require.Equal(t, ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonInvalidSpecification, Message: tc.wantMessage, Retry: true},
				DeriveReadyCondition(objSet.Status.ObservedPhases))
		})
	}
}

func TestUpdateObservedPhasesForReconcile_StatusAndDetails(t *testing.T) {
	now := metav1.Now()
	manyMessages := make([]string, 20)
	for i := range manyMessages {
		manyMessages[i] = fmt.Sprintf("message %d", i)
	}
	truncatedMessages := append(append([]string{}, manyMessages[:17]...), "additional messages were removed for size constraints")

	for _, tc := range []struct {
		name string
		// prior is the status.observedPhases before the update; one entry per phase in phases.
		prior       []ocv1.ObservedPhase
		phases      []machinery.PhaseResult
		wantStatus  []ocv1.PhaseStatus
		wantDetails [][]ocv1.ObjectStatus
	}{
		{
			name:  "collision in an unpaused phase reports ObjectCollision and lists the object as colliding",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionIdle, probes: probePass()},
					&fakeCollisionResult{fakeObjectResult: fakeObjectResult{obj: testConfigMap("cm-b")}},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusObjectCollision},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmEntry("cm-b", colliding),
			}},
		},
		{
			name:  "collision in a paused later phase reports ObjectCollision",
			prior: []ocv1.ObservedPhase{{Name: "p1"}, {Name: "p2"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionIdle, probes: probeFail("not ready")},
				}},
				&fakePhaseResult{name: "p2", objects: []machinery.ObjectResult{
					&fakeCollisionResult{fakeObjectResult: fakeObjectResult{obj: testConfigMap("cm-b"), paused: true}},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusStabilizing, ocv1.PhaseStatusObjectCollision},
			wantDetails: [][]ocv1.ObjectStatus{
				{cmEntry("cm-a", failingProbe("not ready"))},
				{cmEntry("cm-b", colliding)},
			},
		},
		{
			name:  "one object adopted by a newer revision reports Superseded and lists it as superseded",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionProgressed, probes: probePass()},
					&fakeObjectResult{obj: testConfigMap("cm-b"), action: machinery.ActionIdle, probes: probePass()},
				}},
			},
			wantStatus:  []ocv1.PhaseStatus{ocv1.PhaseStatusSuperseded},
			wantDetails: [][]ocv1.ObjectStatus{{cmEntry("cm-a", superseded)}},
		},
		{
			name:  "collision takes precedence over a superseded object, which keeps its failing probe",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionProgressed, probes: probeFail("x")},
					&fakeCollisionResult{fakeObjectResult: fakeObjectResult{obj: testConfigMap("cm-b")}},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusObjectCollision},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmEntry("cm-a", superseded, failingProbe("x")),
				cmEntry("cm-b", colliding),
			}},
		},
		{
			name:  "superseded object with a failing probe lists both facts",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionProgressed, probes: probeFail("x")},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusSuperseded},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmEntry("cm-a", superseded, failingProbe("x")),
			}},
		},
		{
			name:  "all objects synced with passing probes reports Ready",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionIdle, probes: probePass()},
					&fakeObjectResult{obj: testConfigMap("cm-b"), action: machinery.ActionCreated, probes: probePass()},
				}},
			},
			wantStatus:  []ocv1.PhaseStatus{ocv1.PhaseStatusReady},
			wantDetails: [][]ocv1.ObjectStatus{nil},
		},
		{
			name:  "object without a progression probe result counts as passing",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionIdle, probes: boxcuttertypes.ProbeResultContainer{}},
				}},
			},
			wantStatus:  []ocv1.PhaseStatus{ocv1.PhaseStatusReady},
			wantDetails: [][]ocv1.ObjectStatus{nil},
		},
		{
			name:  "all objects synced with a failing probe reports Stabilizing",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionIdle, probes: probeFail("replicas not ready")},
					&fakeObjectResult{obj: testConfigMap("cm-b"), action: machinery.ActionIdle, probes: probePass()},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusStabilizing},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmEntry("cm-a", failingProbe("replicas not ready")),
			}},
		},
		{
			name:  "unknown probe result without messages reports Stabilizing with an unknown probe",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionIdle, probes: probeUnknown()},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusStabilizing},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmEntry("cm-a", unknownProbe),
			}},
		},
		{
			name:  "paused phase with objects not yet created reports Pending without details",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionCreated, paused: true},
				}},
			},
			wantStatus:  []ocv1.PhaseStatus{ocv1.PhaseStatusPending},
			wantDetails: [][]ocv1.ObjectStatus{nil},
		},
		{
			name:  "paused object with a failing probe is not listed",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionIdle, paused: true, probes: probeFail("x")},
				}},
			},
			wantStatus:  []ocv1.PhaseStatus{ocv1.PhaseStatusStabilizing},
			wantDetails: [][]ocv1.ObjectStatus{nil},
		},
		{
			name:  "more than 18 probe messages are cut to 17 plus a truncation notice",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionIdle, probes: probeFail(manyMessages...)},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusStabilizing},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmEntry("cm-a", failingProbe(truncatedMessages...)),
			}},
		},
		{
			name: "an entry written by the previous controller is fully replaced",
			prior: []ocv1.ObservedPhase{{
				Name:   "p1",
				Status: ocv1.PhaseStatus("Reconciling"),
				ObjectDetails: []ocv1.ObjectStatus{
					cmEntry("old", failingProbe()),
				},
			}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionIdle, probes: probePass()},
				}},
			},
			wantStatus:  []ocv1.PhaseStatus{ocv1.PhaseStatusReady},
			wantDetails: [][]ocv1.ObjectStatus{nil},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cos := ocv1.ClusterObjectSet{Status: ocv1.ClusterObjectSetStatus{ObservedPhases: tc.prior}}
			UpdateObservedPhasesForReconcile(&cos, &fakeRevisionResult{phases: tc.phases}, now)

			require.Len(t, cos.Status.ObservedPhases, len(tc.wantStatus))
			for i, phase := range cos.Status.ObservedPhases {
				assert.Equal(t, tc.wantStatus[i], phase.Status, "status of phase %q", phase.Name)
				assert.Equal(t, tc.wantDetails[i], phase.ObjectDetails, "objectDetails of phase %q", phase.Name)
			}
		})
	}
}

func TestUpdateObservedPhasesForTeardown_Details(t *testing.T) {
	now := metav1.Now()
	refA := boxcuttertypes.ToObjectRef(testConfigMap("cm-a"))
	refB := boxcuttertypes.ToObjectRef(testConfigMap("cm-b"))

	for _, tc := range []struct {
		name        string
		prior       []ocv1.ObservedPhase
		result      *fakeTeardownResult
		wantStatus  []ocv1.PhaseStatus
		wantDetails [][]ocv1.ObjectStatus
	}{
		{
			name:  "active phase lists objects awaiting deletion",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			result: &fakeTeardownResult{
				active: "p1",
				phases: []machinery.PhaseTeardownResult{
					&fakePhaseTeardownResult{name: "p1", waiting: []boxcuttertypes.ObjectRef{refA}},
				},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusArchiving},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmEntry("cm-a", awaitingDeletion),
			}},
		},
		{
			name:  "phase waiting for a later phase lists no objects",
			prior: []ocv1.ObservedPhase{{Name: "p1"}, {Name: "p2"}},
			result: &fakeTeardownResult{
				active: "p2",
				phases: []machinery.PhaseTeardownResult{
					&fakePhaseTeardownResult{name: "p2", waiting: []boxcuttertypes.ObjectRef{refB}},
					&fakePhaseTeardownResult{name: "p1", waiting: []boxcuttertypes.ObjectRef{refA}},
				},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusPending, ocv1.PhaseStatusArchiving},
			wantDetails: [][]ocv1.ObjectStatus{
				nil,
				{cmEntry("cm-b", awaitingDeletion)},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cos := ocv1.ClusterObjectSet{Status: ocv1.ClusterObjectSetStatus{ObservedPhases: tc.prior}}
			UpdateObservedPhasesForTeardown(&cos, tc.result, now)

			require.Len(t, cos.Status.ObservedPhases, len(tc.wantStatus))
			for i, phase := range cos.Status.ObservedPhases {
				assert.Equal(t, tc.wantStatus[i], phase.Status, "status of phase %q", phase.Name)
				assert.Equal(t, tc.wantDetails[i], phase.ObjectDetails, "objectDetails of phase %q", phase.Name)
			}
		})
	}
}

func TestObjectReference(t *testing.T) {
	for _, tc := range []struct {
		name string
		gvk  schema.GroupVersionKind
		want ocv1.ObjectReference
	}{
		{
			name: "core object reports a bare version",
			gvk:  corev1.SchemeGroupVersion.WithKind("ConfigMap"),
			want: ocv1.ObjectReference{APIVersion: "v1", Kind: "ConfigMap", Namespace: "ns", Name: "obj"},
		},
		{
			name: "grouped object reports group/version",
			gvk:  schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"},
			want: ocv1.ObjectReference{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "ns", Name: "obj"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, objectReference(tc.gvk, "ns", "obj"))
		})
	}
}
