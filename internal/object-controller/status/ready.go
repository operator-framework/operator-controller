package status

import (
	"fmt"
	"slices"
	"strings"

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
	// Retry requests periodic reconciliation for preflight failures and collisions.
	// Recoverable failures can clear without a watch event; static validation
	// failures retain the same retry policy.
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
				Message: phaseValidationConditionMessage(phase),
				Retry:   true,
			}
		case ocv1.PhaseStatusInvalidSpecification:
			return ReadyOutcome{
				Reason:  ocv1.ClusterObjectSetReasonInvalidSpecification,
				Message: phaseValidationConditionMessage(phase),
				Retry:   true,
			}
		case ocv1.PhaseStatusObjectCollision:
			return ReadyOutcome{
				Reason: ocv1.ClusterObjectSetReasonObjectCollision,
				Message: fmt.Sprintf("Cannot take ownership of %d object(s) in phase %q because they are owned by another controller or already exist. "+
					"Remove the conflicting owner or object, or create a new ClusterObjectSet with a more permissive collisionProtection setting.",
					countObjects(phase, isColliding), phase.Name),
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
		notReady += countObjects(phase, hasFailingProbe)
	}
	msg := "Objects are not yet ready."
	if notReady > 0 {
		msg = fmt.Sprintf("%d object(s) are not yet ready.", notReady)
	}
	return ReadyOutcome{Reason: ocv1.ClusterObjectSetReasonObjectsNotReady, Message: msg}
}

// phaseValidationConditionMessage names the phase and includes a concrete
// failure when available, so users can act on the condition alone.
func phaseValidationConditionMessage(phase ocv1.ObservedPhase) string {
	detail := phase.Message
	for _, obj := range phase.ObjectDetails {
		if len(obj.ValidationErrors) == 0 {
			continue
		}
		name := obj.Object.Name
		if obj.Object.Namespace != "" {
			name = obj.Object.Namespace + "/" + name
		}
		detail = fmt.Sprintf("%s %s: %s", obj.Object.Kind, name, obj.ValidationErrors[0])
		break
	}
	message := fmt.Sprintf("A preflight check rejected phase %q", phase.Name)
	if detail != "" {
		message += ": " + detail
	}
	if !strings.HasSuffix(message, ".") {
		message += "."
	}
	return message
}

// countObjects counts the phase's objectDetails entries matching match.
func countObjects(phase ocv1.ObservedPhase, match func(ocv1.ObjectStatus) bool) int {
	var n int
	for _, obj := range phase.ObjectDetails {
		if match(obj) {
			n++
		}
	}
	return n
}

func isColliding(obj ocv1.ObjectStatus) bool { return obj.Ownership == ocv1.ObjectOwnershipColliding }

func hasFailingProbe(obj ocv1.ObjectStatus) bool { return len(obj.ProbeResults) > 0 }
