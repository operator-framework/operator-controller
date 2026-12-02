package status

import (
	"fmt"
	"slices"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
)

// ReadyOutcome is the ClusterObjectSet Ready condition derived from its phase statuses.
type ReadyOutcome struct {
	// Ready is true only for reason AllObjectsReady.
	Ready bool
	// Reason is one of the ocv1.ClusterObjectSetReason* values.
	Reason string
	// Message is the human-readable condition message.
	Message string
	// Retry reports that the outcome depends on inputs that are not watched
	// (preflight checks and collisions), so reconciliation should be retried
	// periodically.
	Retry bool
}

// DeriveReadyCondition derives the Ready condition from the phase statuses
// computed by UpdateObservedPhasesForReconcile:
//
//  1. The first phase, in spec order, that is PreconditionsNotMet,
//     InvalidSpecification, or ObjectCollision sets that reason.
//  2. Otherwise, any Superseded phase sets Superseded.
//  3. Otherwise, the ClusterObjectSet is ready when every phase is Ready.
//  4. Otherwise, ObjectsNotReady, counting objects with probe diagnostics.
func DeriveReadyCondition(phases []ocv1.ObservedPhase) ReadyOutcome {
	for _, phase := range phases {
		switch phase.Status {
		case ocv1.PhaseStatusPreconditionsNotMet:
			return ReadyOutcome{
				Reason:  ocv1.ClusterObjectSetReasonPreconditionsNotMet,
				Message: fmt.Sprintf("A preflight check rejected phase %q: %s.", phase.Name, phase.Message),
				Retry:   true,
			}
		case ocv1.PhaseStatusInvalidSpecification:
			return ReadyOutcome{
				Reason:  ocv1.ClusterObjectSetReasonInvalidSpecification,
				Message: fmt.Sprintf("A preflight check rejected phase %q: %s.", phase.Name, phase.Message),
				Retry:   true,
			}
		case ocv1.PhaseStatusObjectCollision:
			return ReadyOutcome{
				Reason: ocv1.ClusterObjectSetReasonObjectCollision,
				Message: fmt.Sprintf("Cannot take ownership of %d object(s) in phase %q because they are owned by another controller or already exist. "+
					"Remove the conflicting owner or object, or create a new ClusterObjectSet with a more permissive collisionProtection setting.",
					countObjectsWithDiagnostic(phase, ocv1.ObjectDiagnosticReasonObjectCollision), phase.Name),
				Retry: true,
			}
		}
	}

	if slices.ContainsFunc(phases, func(p ocv1.ObservedPhase) bool { return p.Status == ocv1.PhaseStatusSuperseded }) {
		return ReadyOutcome{
			Reason:  ocv1.ClusterObjectSetReasonSuperseded,
			Message: "Object(s) have been adopted by a newer revision of the object set.",
		}
	}

	if !slices.ContainsFunc(phases, func(p ocv1.ObservedPhase) bool { return p.Status != ocv1.PhaseStatusReady }) {
		return ReadyOutcome{
			Ready:   true,
			Reason:  ocv1.ClusterObjectSetReasonAllObjectsReady,
			Message: "All objects are at the desired state",
		}
	}

	var notReady int
	for _, phase := range phases {
		notReady += countObjectsWithDiagnostic(phase, ocv1.ObjectDiagnosticReasonProgressionProbeFailed, ocv1.ObjectDiagnosticReasonProgressionProbeUnknown)
	}
	msg := "Objects are not yet ready."
	if notReady > 0 {
		msg = fmt.Sprintf("%d object(s) are not yet ready.", notReady)
	}
	return ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonObjectsNotReady, Message: msg}
}

// countObjectsWithDiagnostic counts the phase's objectDetails entries carrying
// a diagnostic with any of the given reasons.
func countObjectsWithDiagnostic(phase ocv1.ObservedPhase, reasons ...string) int {
	var n int
	for _, obj := range phase.ObjectDetails {
		if slices.ContainsFunc(obj.Diagnostics, func(d ocv1.ObjectDiagnostic) bool { return slices.Contains(reasons, d.Reason) }) {
			n++
		}
	}
	return n
}
