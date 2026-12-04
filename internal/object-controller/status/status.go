package status

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubevalidation "k8s.io/apimachinery/pkg/util/validation"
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
	if validationErr := rres.GetValidationError(); validationErr != nil {
		// Static revision validation runs before any phase executes. Its failures
		// are actionable regardless of phase order and do not observe object counts.
		for _, phaseErr := range validationErr.Phases {
			details, message := phaseValidationDetails(&phaseErr)
			updateObservedPhaseStatus(objSet, ocv1.ObservedPhase{
				Name:          phaseErr.PhaseName,
				Status:        ocv1.PhaseStatusInvalidSpecification,
				Message:       message,
				ObjectDetails: details,
			}, now)
		}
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

		if validationErr := pres.GetValidationError(); validationErr != nil {
			if !precedingPhasesComplete {
				observedPhase.Status = ocv1.PhaseStatusPending
				observedPhase.Message = "waiting for earlier phases to complete"
			} else {
				observedPhase.Status = ocv1.PhaseStatusInvalidSpecification
				if isRecoverablePhaseValidation(validationErr) {
					observedPhase.Status = ocv1.PhaseStatusPreconditionsNotMet
				}
				observedPhase.ObjectDetails, observedPhase.Message = phaseValidationDetails(validationErr)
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
			if details, ok := objectEntry(pobj, !pobj.IsPaused()); ok {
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
					Object:   objectReference(ref.GroupVersionKind, ref.Namespace, ref.Name),
					Deletion: ocv1.ObjectDeletionAwaitingDeletion,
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

// progressionProbePasses reports whether obj's progression probe result is True.
// An object without a progression probe result has no probe to fail.
func progressionProbePasses(obj machinery.ObjectResult) bool {
	result, ok := obj.ProbeResults()[types.ProgressProbeType]
	return !ok || result.Status == types.ProbeStatusTrue
}

// maxDetailMessages is the maximum number of messages per probe result or object validation failure.
const maxDetailMessages = 18

// objectEntry returns obj's objectDetails entry and true when obj has at least one
// reportable fact: an ownership it does not hold (Colliding or Superseded), or
// (when includeProbes is set) a progression probe result that is False or Unknown.
func objectEntry(obj machinery.ObjectResult, includeProbes bool) (ocv1.ObjectStatus, bool) {
	var entry ocv1.ObjectStatus

	switch obj.Action() {
	case machinery.ActionCollision:
		entry.Ownership = ocv1.ObjectOwnershipColliding
	case machinery.ActionProgressed:
		entry.Ownership = ocv1.ObjectOwnershipSuperseded
	}

	if includeProbes {
		probes := obj.ProbeResults()
		for _, probeType := range slices.Sorted(maps.Keys(probes)) {
			var status ocv1.ObjectProbeResultStatus
			switch result := probes[probeType]; result.Status {
			case types.ProbeStatusFalse:
				status = ocv1.ObjectProbeResultStatusFalse
			case types.ProbeStatusUnknown:
				status = ocv1.ObjectProbeResultStatusUnknown
			default:
				continue
			}
			entry.ProbeResults = append(entry.ProbeResults, ocv1.ObjectProbeResult{
				Type:     probeType,
				Status:   status,
				Messages: boundedMessages(probes[probeType].Messages),
			})
		}
	}

	if entry.Ownership == "" && len(entry.ProbeResults) == 0 {
		return ocv1.ObjectStatus{}, false
	}
	o := obj.Object()
	entry.Object = objectReference(o.GetObjectKind().GroupVersionKind(), o.GetNamespace(), o.GetName())
	return entry, true
}

// objectReference returns the objectDetails identity of an object.
func objectReference(gvk schema.GroupVersionKind, namespace, name string) ocv1.ObjectReference {
	return ocv1.ObjectReference{
		APIVersion: gvk.GroupVersion().String(),
		Kind:       gvk.Kind,
		Namespace:  namespace,
		Name:       name,
	}
}

// phaseValidationDetails separates object validation failures from errors that
// can only be reported in the phase message.
func phaseValidationDetails(validationErr *validation.PhaseValidationError) ([]ocv1.ObjectStatus, string) {
	var details []ocv1.ObjectStatus
	var phaseMessages []string
	if validationErr.PhaseError != nil {
		phaseMessages = append(phaseMessages, validationErr.PhaseError.Error())
	}
	for _, objErr := range validationErr.Objects {
		ref := objectReference(objErr.ObjectRef.GroupVersionKind, objErr.ObjectRef.Namespace, objErr.ObjectRef.Name)
		if !validStatusObjectReference(ref) {
			// Validation can fail because the identity itself is malformed. Keep
			// that context without writing a reference the status schema rejects.
			phaseMessages = append(phaseMessages, objErr.Error())
			continue
		}
		var messages []string
		for _, err := range objErr.Errors {
			if message := objectValidationMessage(err); message != "" {
				messages = append(messages, message)
			}
		}
		if len(messages) != 0 {
			details = append(details, ocv1.ObjectStatus{Object: ref, ValidationErrors: boundedMessages(messages)})
		}
	}
	if len(details) > 0 {
		summary := "Preflight validation failed for 1 object."
		if len(details) > 1 {
			summary = fmt.Sprintf("Preflight validation failed for %d objects.", len(details))
		}
		phaseMessages = append(phaseMessages, summary)
	}
	return details, truncateMessage(strings.Join(phaseMessages, " "))
}

func objectValidationMessage(err error) string {
	duplicate, ok := errors.AsType[validation.PhaseObjectDuplicationError](err)
	if !ok || len(duplicate.PhaseNames) == 0 {
		return err.Error()
	}
	if len(duplicate.PhaseNames) == 1 {
		return fmt.Sprintf("This object is declared more than once in phase %q. Declare it only once.", duplicate.PhaseNames[0])
	}
	phases := make([]string, len(duplicate.PhaseNames))
	for i, name := range duplicate.PhaseNames {
		phases[i] = strconv.Quote(name)
	}
	return fmt.Sprintf("This object is declared in more than one phase: %s. Declare it in only one phase.", strings.Join(phases, ", "))
}

var (
	statusAPIVersionPattern = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?[a-z]([-a-z0-9]*[a-z0-9])?$`)
	statusKindPattern       = regexp.MustCompile(`^[a-zA-Z]([-a-zA-Z0-9]*[a-zA-Z0-9])?$`)
)

// validStatusObjectReference mirrors the ObjectReference schema. Unlike
// successfully observed objects, failed preflight objects may not satisfy it.
func validStatusObjectReference(ref ocv1.ObjectReference) bool {
	return len(ref.APIVersion) <= 317 && statusAPIVersionPattern.MatchString(ref.APIVersion) &&
		len(ref.Kind) <= 63 && statusKindPattern.MatchString(ref.Kind) &&
		(ref.Namespace == "" || len(kubevalidation.IsDNS1123Label(ref.Namespace)) == 0) &&
		ref.Name != "" && utf8.RuneCountInString(ref.Name) <= 253 &&
		ref.Name != "." && ref.Name != ".." && !strings.ContainsAny(ref.Name, "/%")
}

// boundedMessages truncates messages to the API limits: each message to
// maxMessageLength runes, and at most maxDetailMessages messages, the last
// noting that others were removed.
func boundedMessages(messages []string) []string {
	var out []string
	for _, m := range messages {
		out = append(out, truncateMessage(m))
	}
	if len(out) > maxDetailMessages {
		out = append(out[:maxDetailMessages-1], "additional messages were removed for size constraints")
	}
	return out
}

// isRecoverablePhaseValidation reports whether a PhaseValidationError represents a
// recoverable precondition failure — specifically, a dry-run rejection caused by RBAC
// not yet propagated (Forbidden/Unauthorized), a dependency CRD not yet registered
// (NoMatch), or a dependency such as the target namespace not existing yet (NotFound).
// The controller retries automatically; no spec change is required.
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
// dry-run rejection: Forbidden or Unauthorized (RBAC not yet propagated), a NoMatch
// error (dependency CRD not yet registered), or NotFound (a dependency such as the
// target namespace does not exist yet). errors.As traverses the unwrap
// chain, so this works whether or not the error is further wrapped in a
// validation.DryRunValidationError.
func isRecoverableObjectError(err error) bool {
	return apierrors.IsForbidden(err) ||
		apierrors.IsUnauthorized(err) ||
		apierrors.IsNotFound(err) ||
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
