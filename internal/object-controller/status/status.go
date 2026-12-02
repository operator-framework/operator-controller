package status

import (
	"fmt"
	"maps"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"pkg.package-operator.run/boxcutter/machinery"
	"pkg.package-operator.run/boxcutter/machinery/types"
	"pkg.package-operator.run/boxcutter/validation"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
)

// zeroObjectCounts returns an ObjectCounts aggregate initialized to zero.
func zeroObjectCounts() ocv1.ObjectCounts {
	return ocv1.ObjectCounts{
		Total:   new(int64(0)),
		Present: new(int64(0)),
		Synced:  new(int64(0)),
		Ready:   new(int64(0)),
	}
}

// addObjectCounts adds a phase's counts into the running aggregate. Counts are
// required *int64 pointers that the controller always sets together, but a nil
// (uncomputed) count is treated as zero so a partially populated phase still
// contributes its known counts rather than being dropped entirely.
func addObjectCounts(agg *ocv1.ObjectCounts, counts ocv1.ObjectCounts) {
	*agg.Total += ptr.Deref(counts.Total, 0)
	*agg.Present += ptr.Deref(counts.Present, 0)
	*agg.Synced += ptr.Deref(counts.Synced, 0)
	*agg.Ready += ptr.Deref(counts.Ready, 0)
}

func UpdateObservedPhasesForReconcile(objSet *ocv1.ClusterObjectSet, rres machinery.RevisionResult, now metav1.Time) {
	if objSet == nil || rres == nil {
		return
	}
	if rres.GetValidationError() != nil {
		return
	}

	// Calculate totals from the spec
	phaseTotals := make(map[string]int64)
	for _, phase := range objSet.Spec.Phases {
		phaseTotals[phase.Name] = int64(len(phase.Objects))
	}

	// Phases are reconciled in order; once a phase is incomplete, later phases are
	// only observed read-only (paused). A paused phase's preflight dry-run can fail
	// for reasons that resolve once earlier phases roll out (e.g. a Namespace a
	// later phase depends on has not been created yet), so its validation error is
	// not actionable yet. Only treat a phase's validation error as a terminal
	// validation failure while every preceding phase is complete; otherwise skip it
	// and let the rollout status (and the progress deadline) below take over.
	// Collisions are still reported for paused phases below: an object owned by
	// another controller does not become ownable just because earlier phases roll
	// out, so it remains actionable regardless of phase ordering.
	aggregate := zeroObjectCounts()
	precedingPhasesComplete := true
	for _, pres := range rres.GetPhases() {
		observedPhase := ocv1.ObservedPhase{
			Name: pres.GetName(),
		}
		// Per-phase counts are computed locally to derive the phase status and to
		// feed the object-set aggregate; they are not persisted on the phase status.
		phaseObjectCounts := ocv1.ObjectCounts{
			Total:   new(phaseTotals[pres.GetName()]),
			Present: new(int64(0)),
			Synced:  new(int64(0)),
			Ready:   new(int64(0)),
		}

		if pres.GetValidationError() != nil {
			if !precedingPhasesComplete {
				observedPhase.Status = ocv1.PhaseStatusPending
				observedPhase.Message = "waiting for earlier phases to complete"
			} else if isRecoverablePhaseValidation(pres.GetValidationError()) {
				observedPhase.Status = ocv1.PhaseStatusPreconditionsNotMet
				observedPhase.Message = truncateMessage(pres.GetValidationError().Error())
			} else {
				observedPhase.Status = ocv1.PhaseStatusInvalidSpecification
				observedPhase.Message = truncateMessage(pres.GetValidationError().Error())
			}
			// A validation-error phase is not complete; record that for subsequent phases.
			precedingPhasesComplete = false
			addObjectCounts(&aggregate, phaseObjectCounts)
			updateObservedPhaseStatus(objSet, observedPhase, now)
			continue
		}

		if !pres.IsComplete() {
			precedingPhasesComplete = false
		}

		var (
			hasCollision  bool
			hasProgressed bool
			allSynced     = true
			allProbesPass = true
		)
		for _, pobj := range pres.GetObjects() {
			if pobj.IsComplete() {
				*phaseObjectCounts.Ready++
			}
			synced := false
			switch pobj.Action() {
			case machinery.ActionCreated:
				if !pobj.IsPaused() {
					*phaseObjectCounts.Present++
					*phaseObjectCounts.Synced++
					synced = true
				}
			case machinery.ActionIdle:
				*phaseObjectCounts.Present++
				*phaseObjectCounts.Synced++
				synced = true
			case machinery.ActionProgressed:
				*phaseObjectCounts.Present++
				hasProgressed = true
			case machinery.ActionUpdated, machinery.ActionRecovered:
				*phaseObjectCounts.Present++
				if !pobj.IsPaused() {
					*phaseObjectCounts.Synced++
					synced = true
				}
			case machinery.ActionCollision:
				hasCollision = true
			}
			allSynced = allSynced && synced
			allProbesPass = allProbesPass && progressionProbePasses(pobj)

			// Probe results of paused objects describe expected pending work; only
			// collisions are actionable while a phase is paused.
			if details, ok := objectDiagnostics(pobj, !pobj.IsPaused()); ok {
				observedPhase.ObjectDetails = append(observedPhase.ObjectDetails, details)
			}
		}

		switch {
		case hasCollision:
			observedPhase.Status = ocv1.PhaseStatusObjectCollision
			observedPhase.Message = "one or more objects cannot be adopted under the collision protection policy"
		case hasProgressed:
			observedPhase.Status = ocv1.PhaseStatusSuperseded
			observedPhase.Message = "at least one object has been adopted by a newer revision"
		case allSynced && allProbesPass:
			observedPhase.Status = ocv1.PhaseStatusReady
			observedPhase.Message = "all objects are ready"
		case allSynced:
			observedPhase.Status = ocv1.PhaseStatusStabilizing
			observedPhase.Message = "all objects are synced; waiting for them to become ready"
		default:
			observedPhase.Status = ocv1.PhaseStatusPending
			observedPhase.Message = "waiting for previous phases to be ready"
		}

		addObjectCounts(&aggregate, phaseObjectCounts)
		updateObservedPhaseStatus(objSet, observedPhase, now)
	}
	objSet.Status.ObjectCounts = aggregate
}

func UpdateObservedPhasesForTeardown(objSet *ocv1.ClusterObjectSet, tres machinery.RevisionTeardownResult, now metav1.Time) {
	if objSet == nil || tres == nil {
		return
	}

	// Calculate totals from the spec
	phaseTotals := make(map[string]int64)
	for _, phase := range objSet.Spec.Phases {
		phaseTotals[phase.Name] = int64(len(phase.Objects))
	}

	aggregate := zeroObjectCounts()
	for _, pres := range tres.GetPhases() {
		observedPhase := ocv1.ObservedPhase{
			Name: pres.GetName(),
		}

		// Per-phase counts feed the object-set aggregate but are not persisted
		// on the phase status.
		counts := ocv1.ObjectCounts{
			Total:   new(phaseTotals[pres.GetName()]),
			Present: new(int64(len(pres.Waiting()))),
			Synced:  new(int64(0)),
			Ready:   new(int64(0)),
		}
		addObjectCounts(&aggregate, counts)

		if name, ok := tres.GetActivePhaseName(); ok && name == pres.GetName() {
			observedPhase.Status = ocv1.PhaseStatusArchiving
			observedPhase.Message = "removing all phase objects owned by this object set"
			// Only the active teardown phase lists its objects awaiting deletion.
			for _, ref := range pres.Waiting() {
				observedPhase.ObjectDetails = append(observedPhase.ObjectDetails, ocv1.ObjectStatus{
					APIVersion:  schema.GroupVersion{Group: ref.Group, Version: ref.Version}.String(),
					Kind:        ref.Kind,
					Namespace:   ref.Namespace,
					Name:        ref.Name,
					Diagnostics: []ocv1.ObjectDiagnostic{{Reason: ocv1.ObjectDiagnosticReasonAwaitingDeletion}},
				})
			}
		} else if slices.Contains(tres.GetGonePhaseNames(), pres.GetName()) {
			observedPhase.Status = ocv1.PhaseStatusArchived
			observedPhase.Message = "all phase objects owned by this object set have been removed"
		} else {
			observedPhase.Status = ocv1.PhaseStatusPending
			observedPhase.Message = "waiting for later phases to complete teardown"
		}
		updateObservedPhaseStatus(objSet, observedPhase, now)
	}
	objSet.Status.ObjectCounts = aggregate
}

func updateObservedPhaseStatus(objSet *ocv1.ClusterObjectSet, observedPhase ocv1.ObservedPhase, now metav1.Time) {
	if objSet == nil {
		return
	}

	for i, ophase := range objSet.Status.ObservedPhases {
		if ophase.Name != observedPhase.Name {
			continue
		}
		// Digest is computed once at resolution time (before controller mutations)
		// and is immutable; carry it forward so the full-struct replacement below
		// does not drop the required field.
		observedPhase.Digest = ophase.Digest
		// Preserve CompletedAt once set.
		if !ophase.CompletedAt.IsZero() {
			observedPhase.CompletedAt = ophase.CompletedAt
		}
		if observedPhase.Status == ocv1.PhaseStatusReady && observedPhase.CompletedAt.IsZero() {
			observedPhase.CompletedAt = now
		}
		// LastTransitionTime advances only when Status changes.
		if ophase.Status != observedPhase.Status {
			observedPhase.LastTransitionTime = now
		} else {
			observedPhase.LastTransitionTime = ophase.LastTransitionTime
		}
		objSet.Status.ObservedPhases[i] = observedPhase
		return
	}
	// First time this phase appears in the status.
	if observedPhase.Status == ocv1.PhaseStatusReady && observedPhase.CompletedAt.IsZero() {
		observedPhase.CompletedAt = now
	}
	observedPhase.LastTransitionTime = now
	objSet.Status.ObservedPhases = append(objSet.Status.ObservedPhases, observedPhase)
}

// HasSupersededObject reports whether any object in the phase has been adopted
// by a newer sibling revision (machinery.ActionProgressed). boxcutter only emits
// ActionProgressed for a newer sibling (a foreign owner is a collision), so no
// revision comparison is needed here.
func HasSupersededObject(pres machinery.PhaseResult) bool {
	for _, ores := range pres.GetObjects() {
		if ores.Action() == machinery.ActionProgressed {
			return true
		}
	}
	return false
}

// progressionProbePasses reports whether obj's progression probe result is True.
// An object without a progression probe result has no probe to fail.
func progressionProbePasses(obj machinery.ObjectResult) bool {
	result, ok := obj.ProbeResults()[types.ProgressProbeType]
	return !ok || result.Status == types.ProbeStatusTrue
}

// conflictingOwnerReporter is implemented by collision results that know the
// object's conflicting owner (machinery.ObjectResultCollision).
type conflictingOwnerReporter interface {
	ConflictingOwner() (*metav1.OwnerReference, bool)
}

// maxDiagnosticMessages is the maximum number of messages in an ObjectDiagnostic.
const maxDiagnosticMessages = 18

// objectDiagnostics returns obj's status entry and true when obj has at least one
// reportable diagnostic: an ownership collision, or (when includeProbes is set) a
// progression probe result that is False or Unknown.
func objectDiagnostics(obj machinery.ObjectResult, includeProbes bool) (ocv1.ObjectStatus, bool) {
	var diagnostics []ocv1.ObjectDiagnostic

	if obj.Action() == machinery.ActionCollision {
		msg := "object ownership collision"
		if reporter, ok := obj.(conflictingOwnerReporter); ok {
			if owner, hasOwner := reporter.ConflictingOwner(); hasOwner {
				msg = fmt.Sprintf("%s with %s %q", msg, owner.Kind, owner.Name)
			}
		}
		diagnostics = append(diagnostics, newDiagnostic(ocv1.ObjectDiagnosticReasonObjectCollision, []string{msg}))
	}

	if includeProbes {
		var (
			failed, unknown       []string
			hasFailed, hasUnknown bool
		)
		probes := obj.ProbeResults()
		for _, probeType := range slices.Sorted(maps.Keys(probes)) {
			switch result := probes[probeType]; result.Status {
			case types.ProbeStatusFalse:
				hasFailed = true
				failed = append(failed, result.Messages...)
			case types.ProbeStatusUnknown:
				hasUnknown = true
				unknown = append(unknown, result.Messages...)
			}
		}
		if hasFailed {
			diagnostics = append(diagnostics, newDiagnostic(ocv1.ObjectDiagnosticReasonProgressionProbeFailed, failed))
		}
		if hasUnknown {
			diagnostics = append(diagnostics, newDiagnostic(ocv1.ObjectDiagnosticReasonProgressionProbeUnknown, unknown))
		}
	}

	if len(diagnostics) == 0 {
		return ocv1.ObjectStatus{}, false
	}
	o := obj.Object()
	gvk := o.GetObjectKind().GroupVersionKind()
	return ocv1.ObjectStatus{
		APIVersion:  gvk.GroupVersion().String(),
		Kind:        gvk.Kind,
		Namespace:   o.GetNamespace(),
		Name:        o.GetName(),
		Diagnostics: diagnostics,
	}, true
}

// newDiagnostic returns a diagnostic with messages truncated to the API limits:
// each message to maxMessageLength runes, and at most maxDiagnosticMessages
// messages, the last noting that others were removed.
func newDiagnostic(reason string, messages []string) ocv1.ObjectDiagnostic {
	var out []string
	for _, m := range messages {
		out = append(out, truncateMessage(m))
	}
	if len(out) > maxDiagnosticMessages {
		out = append(out[:maxDiagnosticMessages-1], "additional messages were removed for size constraints")
	}
	return ocv1.ObjectDiagnostic{Reason: reason, Messages: out}
}

// isRecoverablePhaseValidation reports whether a PhaseValidationError represents a
// recoverable precondition failure — specifically, a dry-run rejection caused by RBAC
// not yet propagated (Forbidden/Unauthorized) or a dependency CRD not yet registered
// (NoMatch). The controller retries automatically; no spec change is required.
// Returns false for permanent failures (invalid phase name, schema violations,
// duplicate objects) or any mixture of recoverable and permanent errors.
func isRecoverablePhaseValidation(verr *validation.PhaseValidationError) bool {
	if verr == nil || verr.PhaseError != nil || len(verr.Objects) == 0 {
		return false
	}
	for _, obj := range verr.Objects {
		for _, e := range obj.Errors {
			if !isRecoverableObjectError(e) {
				return false
			}
		}
	}
	return true
}

// isRecoverableObjectError reports whether an object-level error is a recoverable
// dry-run rejection: Forbidden or Unauthorized (RBAC not yet propagated) or a
// NoMatch error (dependency CRD not yet registered). errors.As traverses the unwrap
// chain, so this works whether or not the error is further wrapped in a
// validation.DryRunValidationError.
func isRecoverableObjectError(err error) bool {
	return apierrors.IsForbidden(err) ||
		apierrors.IsUnauthorized(err) ||
		apimeta.IsNoMatchError(err)
}

const maxMessageLength = 1024

// truncateMessage truncates s to at most maxMessageLength runes to fit within the CRD limit.
func truncateMessage(s string) string {
	r := []rune(s)
	if len(r) <= maxMessageLength {
		return s
	}
	return string(r[:maxMessageLength])
}
