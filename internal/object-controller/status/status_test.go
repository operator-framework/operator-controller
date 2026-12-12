package status

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"pkg.package-operator.run/boxcutter/machinery"
	boxcuttertypes "pkg.package-operator.run/boxcutter/machinery/types"
	"pkg.package-operator.run/boxcutter/validation"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
)

func TestPhaseValidationDetails(t *testing.T) {
	manyErrors := make([]error, 19)
	manyErrors[0] = fmt.Errorf("%s", strings.Repeat("é", 1025))
	for i := 1; i < len(manyErrors); i++ {
		manyErrors[i] = fmt.Errorf("invalid field")
	}
	boundedErrors := make([]string, 18)
	boundedErrors[0] = strings.Repeat("é", 1024)
	for i := 1; i < len(boundedErrors)-1; i++ {
		boundedErrors[i] = "invalid field"
	}
	boundedErrors[17] = "additional messages were removed for size constraints"

	for _, tc := range []struct {
		name        string
		failure     validation.PhaseValidationError
		wantDetails []ocv1.ObjectStatus
		wantMessage string
	}{
		{
			name: "invalid identity can only be reported in the phase message",
			failure: validation.PhaseValidationError{PhaseName: "resources", Objects: []validation.ObjectValidationError{{
				ObjectRef: boxcuttertypes.ObjectRef{GroupVersionKind: schema.GroupVersionKind{Version: "v1"}},
				Errors:    []error{fmt.Errorf("kind is required")},
			}}},
			wantMessage: "/v1, Kind= /: kind is required",
		},
		{
			name: "reports a duplicate within one phase and preserves other errors",
			failure: validation.PhaseValidationError{PhaseName: "resources", Objects: []validation.ObjectValidationError{{
				ObjectRef: boxcuttertypes.ToObjectRef(testConfigMap("cm-a")),
				Errors: []error{
					fmt.Errorf("wrapped: %w", validation.PhaseObjectDuplicationError{PhaseNames: []string{"resources"}}),
					fmt.Errorf("another error"),
				},
			}}},
			wantDetails: []ocv1.ObjectStatus{cmEntry("cm-a", func(entry *ocv1.ObjectStatus) {
				entry.ValidationErrors = []string{`This object is declared more than once in phase "resources". Declare it only once.`, "another error"}
			})},
			wantMessage: "Preflight validation failed for 1 object.",
		},
		{
			name: "messages are bounded per object and phase-wide errors stay visible",
			failure: validation.PhaseValidationError{PhaseName: "resources", PhaseError: fmt.Errorf("phase error"), Objects: []validation.ObjectValidationError{
				{ObjectRef: boxcuttertypes.ToObjectRef(testConfigMap("cm-a")), Errors: manyErrors},
				{ObjectRef: boxcuttertypes.ToObjectRef(testConfigMap("cm-b")), Errors: []error{fmt.Errorf("another error")}},
			}},
			wantDetails: []ocv1.ObjectStatus{
				{Object: ocv1.ObjectReference{APIVersion: "v1", Kind: "ConfigMap", Namespace: "ns", Name: "cm-a"}, ValidationErrors: boundedErrors},
				{Object: ocv1.ObjectReference{APIVersion: "v1", Kind: "ConfigMap", Namespace: "ns", Name: "cm-b"}, ValidationErrors: []string{"another error"}},
			},
			wantMessage: "phase error Preflight validation failed for 2 objects.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			details, message := phaseValidationDetails(&tc.failure)
			assert.Equal(t, tc.wantDetails, details)
			assert.Equal(t, tc.wantMessage, message)
		})
	}
}

func TestUpdateObservedPhasesForReconcile(t *testing.T) {
	now := metav1.Now()

	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("ConfigMap"))
	obj.SetName("my-cm")

	t.Run("revision validation error skips all phase updates", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		cos.Status.ObservedPhases[0].Status = ocv1.PhaseStatusStabilizing
		result := &fakeRevisionResult{
			validationError: &validation.RevisionValidationError{},
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: true},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		// phases must not be updated when there is a revision-level validation error
		assert.Equal(t, ocv1.PhaseStatusStabilizing, cos.Status.ObservedPhases[0].Status)
	})

	t.Run("phase validation error when preceding phases are complete reports InvalidSpecification", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		ve := &validation.PhaseValidationError{PhaseName: "p1", PhaseError: fmt.Errorf("phase configuration invalid")}
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: true, validationError: ve},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusInvalidSpecification, cos.Status.ObservedPhases[0].Status)
		assert.Equal(t, "phase configuration invalid", cos.Status.ObservedPhases[0].Message)
		assert.Empty(t, cos.Status.ObservedPhases[0].ObjectDetails)
		assert.Equal(t, int64(1), *cos.Status.ObjectCounts.Total)
	})

	t.Run("forbidden dry-run response reports PreconditionsNotMet not InvalidSpecification", func(t *testing.T) {
		// A Forbidden response means RBAC has not yet propagated; the controller retries
		// automatically so this must not be reported as a permanent InvalidSpecification.
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		forbiddenErr := apierrors.NewForbidden(
			schema.GroupResource{Group: "apps", Resource: "deployments"},
			"my-deploy",
			fmt.Errorf("not allowed"),
		)
		ve := &validation.PhaseValidationError{
			PhaseName: "p1",
			Objects: []validation.ObjectValidationError{
				{
					ObjectRef: boxcuttertypes.ToObjectRef(obj),
					Errors:    []error{forbiddenErr},
				},
			},
		}
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: false, validationError: ve},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusPreconditionsNotMet, cos.Status.ObservedPhases[0].Status)
	})

	t.Run("not found dry-run response (missing namespace) reports PreconditionsNotMet not InvalidSpecification", func(t *testing.T) {
		// A NotFound response means a dependency such as the target namespace does not
		// exist yet; it can appear without a spec change, so the phase keeps retrying.
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		notFoundErr := apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, "missing")
		ve := &validation.PhaseValidationError{
			PhaseName: "p1",
			Objects: []validation.ObjectValidationError{
				{
					ObjectRef: boxcuttertypes.ToObjectRef(obj),
					Errors:    []error{notFoundErr},
				},
			},
		}
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: false, validationError: ve},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		phase := cos.Status.ObservedPhases[0]
		assert.Equal(t, ocv1.PhaseStatusPreconditionsNotMet, phase.Status)
		assert.Equal(t, "Preflight validation failed for 1 object.", phase.Message)
		assert.Equal(t, []ocv1.ObjectStatus{{
			Object:           ocv1.ObjectReference{APIVersion: "v1", Kind: "ConfigMap", Name: "my-cm"},
			ValidationErrors: []string{`namespaces "missing" not found`},
		}}, phase.ObjectDetails)
	})

	t.Run("permanent dry-run response (Invalid) reports InvalidSpecification not PreconditionsNotMet", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		invalidErr := apierrors.NewInvalid(
			schema.GroupKind{Group: "apps", Kind: "Deployment"},
			"my-deploy",
			nil,
		)
		ve := &validation.PhaseValidationError{
			PhaseName: "p1",
			Objects: []validation.ObjectValidationError{
				{
					ObjectRef: boxcuttertypes.ToObjectRef(obj),
					Errors:    []error{invalidErr},
				},
			},
		}
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: false, validationError: ve},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusInvalidSpecification, cos.Status.ObservedPhases[0].Status)
	})

	t.Run("phase validation error when preceding phases are incomplete reports Pending", func(t *testing.T) {
		cos := cosWithPhaseObjects(
			struct {
				name    string
				objects int
			}{"p1", 1},
			struct {
				name    string
				objects int
			}{"p2", 1},
		)
		ve := &validation.PhaseValidationError{PhaseName: "p2", Objects: []validation.ObjectValidationError{
			{ObjectRef: boxcuttertypes.ToObjectRef(obj), Errors: []error{fmt.Errorf("missing dependency")}},
		}}
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				// p1 is incomplete — this sets precedingPhasesComplete = false
				&fakePhaseResult{name: "p1", complete: false, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionIdle},
				}},
				// p2 has a validation error but preceding phase is not complete
				&fakePhaseResult{name: "p2", complete: false, validationError: ve},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusPending, cos.Status.ObservedPhases[1].Status)
		assert.Empty(t, cos.Status.ObservedPhases[1].ObjectDetails)
		assert.Equal(t, int64(2), *cos.Status.ObjectCounts.Total)
	})

	t.Run("per-phase progressed marks phase as Superseded", func(t *testing.T) {
		cos := cosWithPhaseObjects(
			struct {
				name    string
				objects int
			}{"p1", 2},
			struct {
				name    string
				objects int
			}{"p2", 3},
		)
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: false, progressed: true, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionProgressed},
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionProgressed},
				}},
				&fakePhaseResult{name: "p2", complete: false, progressed: true, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionProgressed},
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionProgressed},
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionProgressed},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		require.Len(t, cos.Status.ObservedPhases, 2)
		assert.Equal(t, ocv1.PhaseStatusSuperseded, cos.Status.ObservedPhases[0].Status)
		assert.Equal(t, ocv1.PhaseStatusSuperseded, cos.Status.ObservedPhases[1].Status)
		assert.Equal(t, int64(5), *cos.Status.ObjectCounts.Total)
	})

	t.Run("empty phase with HasProgressed vacuously true does not report Superseded", func(t *testing.T) {
		// boxcutter's HasProgressed() returns true vacuously for a 0-object phase (0 == 0).
		// The len > 0 guard must prevent this from being reported as Superseded.
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 0})
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: true, progressed: true},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusReady, cos.Status.ObservedPhases[0].Status)
	})

	t.Run("complete phase with any ActionProgressed object reports Superseded not Ready", func(t *testing.T) {
		// HasProgressed()==false but the phase is complete and one object has been claimed
		// by a newer revision. The phase must show Superseded, not Ready, so the caller
		// does not treat this revision as the active installed one.
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 2})
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: true, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: true, action: machinery.ActionIdle},
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionProgressed},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusSuperseded, cos.Status.ObservedPhases[0].Status)
	})

	t.Run("collision object is not counted as Present and phase reports Reconciling", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: false, objects: []machinery.ObjectResult{
					&fakeCollisionResult{
						fakeObjectResult: fakeObjectResult{obj: obj, complete: false, probes: boxcuttertypes.ProbeResultContainer{}},
					},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		require.NotNil(t, cos.Status.ObservedPhases)
		assert.Equal(t, ocv1.ObjectCounts{Total: ptr.To(int64(1)), Present: ptr.To(int64(0)), Synced: ptr.To(int64(0)), Ready: ptr.To(int64(0))}, cos.Status.ObjectCounts)
		assert.Equal(t, ocv1.PhaseStatusObjectCollision, cos.Status.ObservedPhases[0].Status)
	})

	t.Run("complete phase reports Ready with full counts", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 2})
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: true, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: true, action: machinery.ActionIdle},
					&fakeObjectResult{obj: obj, complete: true, action: machinery.ActionIdle},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusReady, cos.Status.ObservedPhases[0].Status)
		assert.Equal(t, ocv1.ObjectCounts{Total: ptr.To(int64(2)), Present: ptr.To(int64(2)), Synced: ptr.To(int64(2)), Ready: ptr.To(int64(2))}, cos.Status.ObjectCounts)
	})

	t.Run("all idle objects reports Stabilizing", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 2})
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: false, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: true, action: machinery.ActionIdle, probes: probePass()},
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionIdle, probes: probeFail("not ready")},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusStabilizing, cos.Status.ObservedPhases[0].Status)
		assert.Equal(t, ocv1.ObjectCounts{Total: ptr.To(int64(2)), Present: ptr.To(int64(2)), Synced: ptr.To(int64(2)), Ready: ptr.To(int64(1))}, cos.Status.ObjectCounts)
	})

	t.Run("write actions (Created, Updated, Recovered) count as Synced for non-paused objects", func(t *testing.T) {
		// All three write actions increment Synced for non-paused objects,
		// so a freshly-applied phase immediately transitions to Stabilizing.
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 3})
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: false, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionCreated, probes: probeUnknown()},
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionUpdated, probes: probeUnknown()},
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionRecovered, probes: probeUnknown()},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusStabilizing, cos.Status.ObservedPhases[0].Status)
		assert.Equal(t, ocv1.ObjectCounts{Total: ptr.To(int64(3)), Present: ptr.To(int64(3)), Synced: ptr.To(int64(3)), Ready: ptr.To(int64(0))}, cos.Status.ObjectCounts)
	})

	t.Run("all-paused phase reports Pending with write actions not counted as Synced", func(t *testing.T) {
		// ActionUpdated and ActionRecovered on paused objects do not count as Synced;
		// paused ActionCreated counts as neither Present nor Synced.
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 3})
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: false, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: false, paused: true, action: machinery.ActionUpdated},
					&fakeObjectResult{obj: obj, complete: false, paused: true, action: machinery.ActionRecovered},
					&fakeObjectResult{obj: obj, complete: false, paused: true, action: machinery.ActionCreated},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		// isPaused=true → default case → Pending (read-only while earlier phase is rolling out)
		assert.Equal(t, ocv1.PhaseStatusPending, cos.Status.ObservedPhases[0].Status)
		// ActionUpdated+paused: Present; ActionRecovered+paused: Present; ActionCreated+paused: nothing
		assert.Equal(t, ocv1.ObjectCounts{Total: ptr.To(int64(3)), Present: ptr.To(int64(2)), Synced: ptr.To(int64(0)), Ready: ptr.To(int64(0))}, cos.Status.ObjectCounts)
	})

	t.Run("phase with paused objects from blocked preceding phase reports Pending", func(t *testing.T) {
		cos := cosWithPhaseObjects(
			struct {
				name    string
				objects int
			}{"phase-1", 2},
			struct {
				name    string
				objects int
			}{"phase-2", 3},
		)
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "phase-1", complete: true, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: true, action: machinery.ActionIdle},
					&fakeObjectResult{obj: obj, complete: true, action: machinery.ActionIdle},
				}},
				&fakePhaseResult{name: "phase-2", complete: false, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: true, paused: true, action: machinery.ActionIdle},
					&fakeObjectResult{obj: obj, complete: false, paused: true, action: machinery.ActionUpdated},
					&fakeObjectResult{obj: obj, complete: false, paused: true, action: machinery.ActionCreated},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		require.Len(t, cos.Status.ObservedPhases, 2)
		assert.Equal(t, ocv1.PhaseStatusPending, cos.Status.ObservedPhases[1].Status)
		// p1: Total2,Present2,Synced2,Ready2 — p2: Total3,Present2,Synced1,Ready1
		assert.Equal(t, ocv1.ObjectCounts{Total: ptr.To(int64(5)), Present: ptr.To(int64(4)), Synced: ptr.To(int64(3)), Ready: ptr.To(int64(3))}, cos.Status.ObjectCounts)
		// Pending work of paused objects is expected and not reported.
		assert.Empty(t, cos.Status.ObservedPhases[1].ObjectDetails)
	})

	t.Run("Ready phase has no objectDetails", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 2})
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: true, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: true, action: machinery.ActionIdle},
					&fakeObjectResult{obj: obj, complete: true, action: machinery.ActionIdle},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusReady, cos.Status.ObservedPhases[0].Status)
		assert.Empty(t, cos.Status.ObservedPhases[0].ObjectDetails)
	})

	t.Run("Superseded phase lists its superseded objects", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 2})
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: false, progressed: true, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionProgressed},
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionProgressed},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusSuperseded, cos.Status.ObservedPhases[0].Status)
		require.Len(t, cos.Status.ObservedPhases[0].ObjectDetails, 2)
		for _, entry := range cos.Status.ObservedPhases[0].ObjectDetails {
			assert.Equal(t, ocv1.ObjectOwnershipSuperseded, entry.Ownership)
			assert.Empty(t, entry.ProbeResults)
		}
	})

	t.Run("Stabilizing phase populates objectDetails", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 2})
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: false, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: true, action: machinery.ActionIdle, probes: probePass()},
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionIdle, probes: probeFail("not ready")},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		assert.Equal(t, ocv1.PhaseStatusStabilizing, cos.Status.ObservedPhases[0].Status)
		assert.Len(t, cos.Status.ObservedPhases[0].ObjectDetails, 1)
	})

	t.Run("aggregate ObjectCounts sums across phases", func(t *testing.T) {
		cos := cosWithPhaseObjects(
			struct {
				name    string
				objects int
			}{"p1", 2},
			struct {
				name    string
				objects int
			}{"p2", 3},
		)
		result := &fakeRevisionResult{
			phases: []machinery.PhaseResult{
				&fakePhaseResult{name: "p1", complete: true, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: true, action: machinery.ActionIdle},
					&fakeObjectResult{obj: obj, complete: true, action: machinery.ActionIdle},
				}},
				&fakePhaseResult{name: "p2", complete: false, objects: []machinery.ObjectResult{
					&fakeObjectResult{obj: obj, complete: false, action: machinery.ActionIdle},
				}},
			},
		}
		UpdateObservedPhasesForReconcile(&cos, result, now)
		// p1: Total=2,Present=2,Synced=2,Ready=2 — p2: Total=3,Present=1,Synced=1,Ready=0
		assert.Equal(t, ocv1.ObjectCounts{Total: ptr.To(int64(5)), Present: ptr.To(int64(3)), Synced: ptr.To(int64(3)), Ready: ptr.To(int64(2))}, cos.Status.ObjectCounts)
	})
}

func TestUpdateObservedPhasesForTeardown(t *testing.T) {
	now := metav1.Now()

	t.Run("active phase gets Archiving status with message", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 3})
		result := &fakeTeardownResult{
			active: "p1",
			phases: []machinery.PhaseTeardownResult{
				&fakePhaseTeardownResult{name: "p1", waiting: []boxcuttertypes.ObjectRef{{}, {}}},
			},
		}
		UpdateObservedPhasesForTeardown(&cos, result, now)
		require.Len(t, cos.Status.ObservedPhases, 1)
		phase := cos.Status.ObservedPhases[0]
		assert.Equal(t, ocv1.PhaseStatusArchiving, phase.Status)
		assert.Equal(t, "removing all phase objects owned by this object set", phase.Message)
		assert.Equal(t, ocv1.ObjectCounts{Total: ptr.To(int64(3)), Present: ptr.To(int64(2)), Synced: ptr.To(int64(0)), Ready: ptr.To(int64(0))}, cos.Status.ObjectCounts)
		assert.Len(t, phase.ObjectDetails, 2)
	})

	t.Run("objectDetails report awaiting deletion with the object identity", func(t *testing.T) {
		waitingObj := &unstructured.Unstructured{}
		waitingObj.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("ConfigMap"))
		waitingObj.SetName("my-cm")
		waitingObj.SetNamespace("default")
		ref := boxcuttertypes.ToObjectRef(waitingObj)

		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		result := &fakeTeardownResult{
			active: "p1",
			phases: []machinery.PhaseTeardownResult{
				&fakePhaseTeardownResult{name: "p1", waiting: []boxcuttertypes.ObjectRef{ref}},
			},
		}
		UpdateObservedPhasesForTeardown(&cos, result, now)
		require.Len(t, cos.Status.ObservedPhases[0].ObjectDetails, 1)
		detail := cos.Status.ObservedPhases[0].ObjectDetails[0]
		assert.Equal(t, ocv1.ObjectReference{APIVersion: "v1", Kind: "ConfigMap", Namespace: "default", Name: "my-cm"}, detail.Object)
		assert.Equal(t, ocv1.ObjectDeletionAwaitingDeletion, detail.Deletion)
	})

	t.Run("gone phase gets Archived status with message", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 5})
		result := &fakeTeardownResult{
			gone: []string{"p1"},
			phases: []machinery.PhaseTeardownResult{
				&fakePhaseTeardownResult{name: "p1"},
			},
		}
		UpdateObservedPhasesForTeardown(&cos, result, now)
		require.Len(t, cos.Status.ObservedPhases, 1)
		phase := cos.Status.ObservedPhases[0]
		assert.Equal(t, ocv1.PhaseStatusArchived, phase.Status)
		assert.Equal(t, ocv1.ObjectCounts{Total: ptr.To(int64(5)), Present: ptr.To(int64(0)), Synced: ptr.To(int64(0)), Ready: ptr.To(int64(0))}, cos.Status.ObjectCounts)

		assert.Empty(t, phase.ObjectDetails)
	})

	t.Run("multi-phase teardown: status, messages, and aggregate counts", func(t *testing.T) {
		cos := cosWithPhaseObjects(
			struct {
				name    string
				objects int
			}{"p1", 2},
			struct {
				name    string
				objects int
			}{"p2", 3},
			struct {
				name    string
				objects int
			}{"p3", 4},
		)
		result := &fakeTeardownResult{
			active: "p2",
			gone:   []string{"p3"},
			phases: []machinery.PhaseTeardownResult{
				&fakePhaseTeardownResult{name: "p3"},
				&fakePhaseTeardownResult{name: "p2", waiting: []boxcuttertypes.ObjectRef{{}, {}}},
				&fakePhaseTeardownResult{name: "p1", waiting: []boxcuttertypes.ObjectRef{{}, {}}},
			},
		}
		UpdateObservedPhasesForTeardown(&cos, result, now)
		require.Len(t, cos.Status.ObservedPhases, 3)

		phases := cos.Status.ObservedPhases

		// p1 — pending, waiting for later phases to complete
		assert.Equal(t, ocv1.PhaseStatusPending, phases[0].Status)
		assert.Equal(t, "waiting for later phases to complete teardown", phases[0].Message)
		// Only the active teardown phase lists its objects.
		assert.Empty(t, phases[0].ObjectDetails)

		// p2 — active teardown
		assert.Equal(t, ocv1.PhaseStatusArchiving, phases[1].Status)
		assert.Equal(t, "removing all phase objects owned by this object set", phases[1].Message)
		assert.Len(t, phases[1].ObjectDetails, 2)

		// p3 — complete (in GonePhaseNames), no waiting objects
		assert.Equal(t, ocv1.PhaseStatusArchived, phases[2].Status)

		assert.Empty(t, phases[2].ObjectDetails)

		// aggregate
		assert.Equal(t, ocv1.ObjectCounts{Total: ptr.To(int64(9)), Present: ptr.To(int64(4)), Synced: ptr.To(int64(0)), Ready: ptr.To(int64(0))}, cos.Status.ObjectCounts)
	})

	t.Run("phase absent from GetPhases retains its previous status", func(t *testing.T) {
		cos := cosWithPhaseObjects(
			struct {
				name    string
				objects int
			}{"p1", 2},
			struct {
				name    string
				objects int
			}{"p2", 3},
		)
		// Set a recognisable prior status on p1
		cos.Status.ObservedPhases[0].Status = ocv1.PhaseStatusStabilizing
		// Only p2 has a result; p1 is absent from GetPhases
		result := &fakeTeardownResult{
			active: "p2",
			phases: []machinery.PhaseTeardownResult{
				&fakePhaseTeardownResult{name: "p2", waiting: []boxcuttertypes.ObjectRef{{}}},
			},
		}
		UpdateObservedPhasesForTeardown(&cos, result, now)
		require.Len(t, cos.Status.ObservedPhases, 2)
		// p1 not in GetPhases — must not be touched
		assert.Equal(t, ocv1.PhaseStatusStabilizing, cos.Status.ObservedPhases[0].Status)
	})

	t.Run("CompletedAt is not stamped on non-Ready teardown phases", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 2})
		result := &fakeTeardownResult{
			active: "p1",
			phases: []machinery.PhaseTeardownResult{
				&fakePhaseTeardownResult{name: "p1", waiting: []boxcuttertypes.ObjectRef{{}}},
			},
		}
		UpdateObservedPhasesForTeardown(&cos, result, now)
		assert.True(t, cos.Status.ObservedPhases[0].CompletedAt.IsZero())
	})

	t.Run("CompletedAt from previous reconcile is preserved through teardown", func(t *testing.T) {
		earlier := metav1.NewTime(now.Add(-time.Hour))
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 2})
		cos.Status.ObservedPhases[0].CompletedAt = earlier
		result := &fakeTeardownResult{
			active: "p1",
			phases: []machinery.PhaseTeardownResult{
				&fakePhaseTeardownResult{name: "p1", waiting: []boxcuttertypes.ObjectRef{{}}},
			},
		}
		UpdateObservedPhasesForTeardown(&cos, result, now)
		require.NotNil(t, cos.Status.ObservedPhases[0].CompletedAt)
		assert.Equal(t, earlier, cos.Status.ObservedPhases[0].CompletedAt)
	})
}

func TestUpdateObservedPhaseStatus(t *testing.T) {
	fixedNow := metav1.NewTime(time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC))
	earlier := metav1.NewTime(fixedNow.Add(-time.Hour))

	t.Run("sets CompletedAt on first Ready status", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		updateObservedPhaseStatus(&cos, ocv1.ObservedPhase{Name: "p1", Status: ocv1.PhaseStatusReady}, fixedNow)
		require.NotNil(t, cos.Status.ObservedPhases[0].CompletedAt)
		assert.Equal(t, fixedNow, cos.Status.ObservedPhases[0].CompletedAt)
	})

	t.Run("does not set CompletedAt on non-Ready status", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		updateObservedPhaseStatus(&cos, ocv1.ObservedPhase{Name: "p1", Status: ocv1.PhaseStatusStabilizing}, fixedNow)
		assert.True(t, cos.Status.ObservedPhases[0].CompletedAt.IsZero())
	})

	t.Run("preserves existing CompletedAt regardless of current status", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		cos.Status.ObservedPhases[0].CompletedAt = earlier
		updateObservedPhaseStatus(&cos, ocv1.ObservedPhase{Name: "p1", Status: ocv1.PhaseStatusArchiving}, fixedNow)
		require.NotNil(t, cos.Status.ObservedPhases[0].CompletedAt)
		assert.Equal(t, earlier, cos.Status.ObservedPhases[0].CompletedAt)
	})

	t.Run("advances LastTransitionTime on status change", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		cos.Status.ObservedPhases[0].Status = ocv1.PhaseStatusPending
		cos.Status.ObservedPhases[0].LastTransitionTime = earlier
		updateObservedPhaseStatus(&cos, ocv1.ObservedPhase{Name: "p1", Status: ocv1.PhaseStatusStabilizing}, fixedNow)
		assert.Equal(t, fixedNow, cos.Status.ObservedPhases[0].LastTransitionTime)
	})

	t.Run("preserves LastTransitionTime when status is unchanged", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		cos.Status.ObservedPhases[0].Status = ocv1.PhaseStatusStabilizing
		cos.Status.ObservedPhases[0].LastTransitionTime = earlier
		updateObservedPhaseStatus(&cos, ocv1.ObservedPhase{Name: "p1", Status: ocv1.PhaseStatusStabilizing}, fixedNow)
		assert.Equal(t, earlier, cos.Status.ObservedPhases[0].LastTransitionTime)
	})

	t.Run("preserves Digest from previous observation", func(t *testing.T) {
		cos := cosWithPhaseObjects(struct {
			name    string
			objects int
		}{"p1", 1})
		cos.Status.ObservedPhases[0].Digest = "sha256:abc123"
		updateObservedPhaseStatus(&cos, ocv1.ObservedPhase{Name: "p1", Status: ocv1.PhaseStatusStabilizing}, fixedNow)
		assert.Equal(t, "sha256:abc123", cos.Status.ObservedPhases[0].Digest)
	})

	t.Run("appends new phase when not yet in ObservedPhases", func(t *testing.T) {
		// Start with a COS that has no pre-existing ObservedPhases
		cos := ocv1.ClusterObjectSet{
			Spec: cosSpecWithPhaseObjects(struct {
				name    string
				objects int
			}{"p1", 1}),
		}
		updateObservedPhaseStatus(&cos, ocv1.ObservedPhase{Name: "p1", Status: ocv1.PhaseStatusStabilizing}, fixedNow)
		require.Len(t, cos.Status.ObservedPhases, 1)
		assert.Equal(t, "p1", cos.Status.ObservedPhases[0].Name)
		assert.Equal(t, ocv1.PhaseStatusStabilizing, cos.Status.ObservedPhases[0].Status)
		assert.Equal(t, fixedNow, cos.Status.ObservedPhases[0].LastTransitionTime)
	})
}

func TestTruncateMessage(t *testing.T) {
	t.Run("short message unchanged", func(t *testing.T) {
		assert.Equal(t, "hello", truncateMessage("hello"))
	})

	t.Run("message at limit unchanged", func(t *testing.T) {
		s := strings.Repeat("a", maxMessageLength)
		assert.Equal(t, s, truncateMessage(s))
	})

	t.Run("message over limit truncated to maxMessageLength runes", func(t *testing.T) {
		s := strings.Repeat("a", maxMessageLength+10)
		result := truncateMessage(s)
		assert.Len(t, []rune(result), maxMessageLength)
	})
}

type fakeRevisionResult struct {
	validationError *validation.RevisionValidationError
	phases          []machinery.PhaseResult
	progressed      bool
	complete        bool
}

func (f *fakeRevisionResult) GetValidationError() *validation.RevisionValidationError {
	return f.validationError
}
func (f *fakeRevisionResult) GetPhases() []machinery.PhaseResult { return f.phases }
func (f *fakeRevisionResult) InTransition() bool                 { return false }
func (f *fakeRevisionResult) IsComplete() bool                   { return f.complete }
func (f *fakeRevisionResult) HasProgressed() bool                { return f.progressed }
func (f *fakeRevisionResult) String() string                     { return "" }

type fakePhaseResult struct {
	name            string
	complete        bool
	progressed      bool
	objects         []machinery.ObjectResult
	validationError *validation.PhaseValidationError
}

func (f *fakePhaseResult) GetName() string                      { return f.name }
func (f *fakePhaseResult) IsComplete() bool                     { return f.complete }
func (f *fakePhaseResult) HasProgressed() bool                  { return f.progressed }
func (f *fakePhaseResult) GetObjects() []machinery.ObjectResult { return f.objects }
func (f *fakePhaseResult) InTransition() bool                   { return false }
func (f *fakePhaseResult) String() string                       { return f.name }
func (f *fakePhaseResult) GetValidationError() *validation.PhaseValidationError {
	return f.validationError
}

type fakeObjectResult struct {
	obj      machinery.Object
	complete bool
	paused   bool
	probes   boxcuttertypes.ProbeResultContainer
	action   machinery.Action
}

func (f *fakeObjectResult) Object() machinery.Object                          { return f.obj }
func (f *fakeObjectResult) IsComplete() bool                                  { return f.complete }
func (f *fakeObjectResult) IsPaused() bool                                    { return f.paused }
func (f *fakeObjectResult) ProbeResults() boxcuttertypes.ProbeResultContainer { return f.probes }
func (f *fakeObjectResult) Action() machinery.Action                          { return f.action }
func (f *fakeObjectResult) String() string                                    { return "" }

type fakeCollisionResult struct {
	fakeObjectResult
	owner *metav1.OwnerReference
}

func (f *fakeCollisionResult) Action() machinery.Action { return machinery.ActionCollision }
func (f *fakeCollisionResult) ConflictingOwner() (*metav1.OwnerReference, bool) {
	return f.owner, f.owner != nil
}

type fakeTeardownResult struct {
	complete bool
	active   string
	gone     []string
	phases   []machinery.PhaseTeardownResult
	waiting  []string
}

func (f *fakeTeardownResult) IsComplete() bool                           { return f.complete }
func (f *fakeTeardownResult) GetPhases() []machinery.PhaseTeardownResult { return f.phases }
func (f *fakeTeardownResult) GetActivePhaseName() (string, bool)         { return f.active, f.active != "" }
func (f *fakeTeardownResult) GetWaitingPhaseNames() []string             { return f.waiting }
func (f *fakeTeardownResult) GetGonePhaseNames() []string                { return f.gone }
func (f *fakeTeardownResult) String() string                             { return "" }

type fakePhaseTeardownResult struct {
	name    string
	waiting []boxcuttertypes.ObjectRef
}

func (f *fakePhaseTeardownResult) GetName() string                     { return f.name }
func (f *fakePhaseTeardownResult) IsComplete() bool                    { return len(f.waiting) == 0 }
func (f *fakePhaseTeardownResult) Gone() []boxcuttertypes.ObjectRef    { return nil }
func (f *fakePhaseTeardownResult) Waiting() []boxcuttertypes.ObjectRef { return f.waiting }
func (f *fakePhaseTeardownResult) String() string                      { return f.name }

func cosSpecWithPhaseObjects(phaseDefs ...struct {
	name    string
	objects int
}) ocv1.ClusterObjectSetSpec {
	phases := make([]ocv1.ClusterObjectSetPhase, len(phaseDefs))
	for i, pd := range phaseDefs {
		objs := make([]ocv1.ClusterObjectSetObject, pd.objects)
		phases[i] = ocv1.ClusterObjectSetPhase{Name: pd.name, Objects: objs}
	}
	return ocv1.ClusterObjectSetSpec{
		ClusterObjectSetContent: ocv1.ClusterObjectSetContent{
			Phases: phases,
		},
	}
}

func cosWithPhaseObjects(phaseDefs ...struct {
	name    string
	objects int
}) ocv1.ClusterObjectSet {
	phases := make([]ocv1.ClusterObjectSetPhase, len(phaseDefs))
	observedPhases := make([]ocv1.ObservedPhase, len(phaseDefs))
	for i, pd := range phaseDefs {
		objs := make([]ocv1.ClusterObjectSetObject, pd.objects)
		phases[i] = ocv1.ClusterObjectSetPhase{Name: pd.name, Objects: objs}
		observedPhases[i] = ocv1.ObservedPhase{Name: pd.name}
	}
	return ocv1.ClusterObjectSet{
		Spec: ocv1.ClusterObjectSetSpec{
			ClusterObjectSetContent: ocv1.ClusterObjectSetContent{
				Phases: phases,
			},
		},
		Status: ocv1.ClusterObjectSetStatus{
			ObservedPhases: observedPhases,
		},
	}
}
