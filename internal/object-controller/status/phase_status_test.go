package status

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"pkg.package-operator.run/boxcutter/machinery"
	boxcuttertypes "pkg.package-operator.run/boxcutter/machinery/types"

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

func cmDetail(name string, diags ...ocv1.ObjectDiagnostic) ocv1.ObjectStatus {
	return ocv1.ObjectStatus{APIVersion: "v1", Kind: "ConfigMap", Namespace: "ns", Name: name, Diagnostics: diags}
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
			name:  "collision in an unpaused phase reports ObjectCollision with a collision diagnostic",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionIdle, probes: probePass()},
					&fakeCollisionResult{fakeObjectResult: fakeObjectResult{obj: testConfigMap("cm-b")}},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusObjectCollision},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmDetail("cm-b", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonObjectCollision, Messages: []string{"object ownership collision"}}),
			}},
		},
		{
			name:  "collision diagnostic names the conflicting owner when known",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeCollisionResult{
						fakeObjectResult: fakeObjectResult{obj: testConfigMap("cm-b")},
						owner:            &metav1.OwnerReference{Kind: "Deployment", Name: "other"},
					},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusObjectCollision},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmDetail("cm-b", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonObjectCollision, Messages: []string{`object ownership collision with Deployment "other"`}}),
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
				{cmDetail("cm-a", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonProgressionProbeFailed, Messages: []string{"not ready"}})},
				{cmDetail("cm-b", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonObjectCollision, Messages: []string{"object ownership collision"}})},
			},
		},
		{
			name:  "one object adopted by a newer revision reports Superseded",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionProgressed, probes: probePass()},
					&fakeObjectResult{obj: testConfigMap("cm-b"), action: machinery.ActionIdle, probes: probePass()},
				}},
			},
			wantStatus:  []ocv1.PhaseStatus{ocv1.PhaseStatusSuperseded},
			wantDetails: [][]ocv1.ObjectStatus{nil},
		},
		{
			name:  "collision takes precedence over a superseded object, which keeps its probe diagnostic",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionProgressed, probes: probeFail("x")},
					&fakeCollisionResult{fakeObjectResult: fakeObjectResult{obj: testConfigMap("cm-b")}},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusObjectCollision},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmDetail("cm-a", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonProgressionProbeFailed, Messages: []string{"x"}}),
				cmDetail("cm-b", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonObjectCollision, Messages: []string{"object ownership collision"}}),
			}},
		},
		{
			name:  "superseded object with a failing probe keeps its probe diagnostic",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionProgressed, probes: probeFail("x")},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusSuperseded},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmDetail("cm-a", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonProgressionProbeFailed, Messages: []string{"x"}}),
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
				cmDetail("cm-a", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonProgressionProbeFailed, Messages: []string{"replicas not ready"}}),
			}},
		},
		{
			name:  "unknown probe result without messages reports Stabilizing with an unknown diagnostic",
			prior: []ocv1.ObservedPhase{{Name: "p1"}},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: testConfigMap("cm-a"), action: machinery.ActionIdle, probes: probeUnknown()},
				}},
			},
			wantStatus: []ocv1.PhaseStatus{ocv1.PhaseStatusStabilizing},
			wantDetails: [][]ocv1.ObjectStatus{{
				cmDetail("cm-a", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonProgressionProbeUnknown}),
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
			name:  "paused object with a failing probe gets no probe diagnostic",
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
				cmDetail("cm-a", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonProgressionProbeFailed, Messages: truncatedMessages}),
			}},
		},
		{
			name: "an entry written by the previous controller is fully replaced",
			prior: []ocv1.ObservedPhase{{
				Name:   "p1",
				Status: ocv1.PhaseStatus("Reconciling"),
				ObjectDetails: []ocv1.ObjectStatus{
					cmDetail("old", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonProgressionProbeFailed}),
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
				cmDetail("cm-a", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonAwaitingDeletion}),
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
				{cmDetail("cm-b", ocv1.ObjectDiagnostic{Reason: ocv1.ObjectDiagnosticReasonAwaitingDeletion})},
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
