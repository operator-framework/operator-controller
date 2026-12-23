/*
Copyright 2023.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controllers

import (
	"errors"
	"fmt"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	ocv1 "github.com/operator-framework/operator-controller/api/v1"
	errorutil "github.com/operator-framework/operator-controller/internal/shared/util/error"
)

const (
	// maxConditionMessageLength set the max message length allowed by Kubernetes.
	maxConditionMessageLength = 32768
	// truncationSuffix is the suffix added when a message is cut.
	truncationSuffix = "\n\n... [message truncated]"
)

// truncateMessage cuts long messages to fit Kubernetes condition limits
func truncateMessage(message string) string {
	if len(message) <= maxConditionMessageLength {
		return message
	}

	maxContent := maxConditionMessageLength - len(truncationSuffix)
	return message[:maxContent] + truncationSuffix
}

// SetStatusCondition wraps apimeta.SetStatusCondition and ensures the message is always truncated
// This should be used throughout the codebase instead of apimeta.SetStatusCondition directly
func SetStatusCondition(conditions *[]metav1.Condition, condition metav1.Condition) {
	condition.Message = truncateMessage(condition.Message)
	apimeta.SetStatusCondition(conditions, condition)
}

// setInstalledStatusFromRevisionStates sets the installed status based on the given installedBundle.
func setInstalledStatusFromRevisionStates(ext *ocv1.ClusterExtension, revisionStates *RevisionStates) {
	// Nothing is installed
	if revisionStates.Installed == nil {
		setInstallStatus(ext, nil)
		reason := determineFailureReason(revisionStates.RollingOut)
		setInstalledStatusConditionFalse(ext, reason, "No bundle installed")
		return
	}
	// Something is installed
	installStatus := &ocv1.ClusterExtensionInstallStatus{
		Bundle: revisionStates.Installed.BundleMetadata,
	}
	setInstallStatus(ext, installStatus)
	setInstalledStatusConditionSuccess(ext, fmt.Sprintf("Installed bundle %s successfully", revisionStates.Installed.Image))
}

// determineFailureReason determines the appropriate reason for the Installed condition
// when no bundle is installed (Installed: False).
//
// Returns Failed when:
//   - No rolling revisions exist (nothing to install)
//   - The latest rolling revision has Ready condition with Reason: ObjectCollision, PreconditionsNotMet, or InvalidSpecification (an error occurred)
//
// Returns Absent when:
//   - Rolling revisions exist with the latest not reporting an error reason on Ready (healthy phased rollout in progress)
//
// Rationale:
//   - Failed: Semantically indicates an error prevented installation
//   - Absent: Semantically indicates "not there yet" (neutral state, e.g., during healthy rollout)
//   - ObjectCollision (a foreign owner), PreconditionsNotMet (a preflight precondition not yet met),
//     or InvalidSpecification (an invalid revision spec) on Ready indicates an error
//   - A transient error leaves the Ready condition unchanged (or absent), so it maps to Absent, not Failed
//   - Other Ready reasons indicate healthy progress or terminal states handled elsewhere
//   - Only the LATEST revision matters - old errors superseded by newer healthy revisions should not cause Failed
//
// Note: rollingRevisions are sorted in ascending order by Spec.Revision (oldest to newest),
// so the latest revision is the LAST element in the array.
func determineFailureReason(rollingRevisions []*RevisionMetadata) string {
	if len(rollingRevisions) == 0 {
		return ocv1.ClusterExtensionReasonFailed
	}
	// Latest revision is the last element (sorted ascending by Spec.Revision).
	latestRevision := rollingRevisions[len(rollingRevisions)-1]
	readyCond := apimeta.FindStatusCondition(latestRevision.Conditions, ocv1.ClusterObjectSetTypeReady)
	// ObjectCollision (an object is owned by another revision/controller),
	// PreconditionsNotMet (a preflight precondition not yet met), or InvalidSpecification
	// (an invalid revision spec) on the Ready condition all indicate an error prevented installation.
	if readyCond != nil && (readyCond.Reason == ocv1.ClusterObjectSetReasonObjectCollision ||
		readyCond.Reason == ocv1.ClusterObjectSetReasonPreconditionsNotMet ||
		readyCond.Reason == ocv1.ClusterObjectSetReasonInvalidSpecification) {
		return ocv1.ClusterExtensionReasonFailed
	}

	// No error detected in latest revision - it's progressing healthily (RollingOut) or no conditions set
	// Use Absent for neutral "not installed yet" state
	return ocv1.ClusterExtensionReasonAbsent
}

// setInstalledStatusConditionSuccess sets the installed status condition to success.
func setInstalledStatusConditionSuccess(ext *ocv1.ClusterExtension, message string) {
	SetStatusCondition(&ext.Status.Conditions, metav1.Condition{
		Type:               ocv1.ClusterExtensionTypeInstalled,
		Status:             metav1.ConditionTrue,
		Reason:             ocv1.ClusterExtensionReasonSucceeded,
		Message:            message,
		ObservedGeneration: ext.GetGeneration(),
	})
}

// setInstalledStatusConditionFailed sets the installed status condition to failed.
func setInstalledStatusConditionFalse(ext *ocv1.ClusterExtension, reason string, message string) {
	SetStatusCondition(&ext.Status.Conditions, metav1.Condition{
		Type:               ocv1.ClusterExtensionTypeInstalled,
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: ext.GetGeneration(),
	})
}

// setInstalledStatusConditionUnknown sets the installed status condition to unknown.
func setInstalledStatusConditionUnknown(ext *ocv1.ClusterExtension, message string) {
	SetStatusCondition(&ext.Status.Conditions, metav1.Condition{
		Type:               ocv1.ClusterExtensionTypeInstalled,
		Status:             metav1.ConditionUnknown,
		Reason:             ocv1.ClusterExtensionReasonFailed,
		Message:            message,
		ObservedGeneration: ext.GetGeneration(),
	})
}

func setInstallStatus(ext *ocv1.ClusterExtension, installStatus *ocv1.ClusterExtensionInstallStatus) {
	ext.Status.Install = installStatus
}

func setStatusProgressing(ext *ocv1.ClusterExtension, err error) {
	progressingCond := metav1.Condition{
		Type:               ocv1.ClusterExtensionTypeProgressing,
		Status:             metav1.ConditionFalse,
		Reason:             ocv1.ClusterExtensionReasonSucceeded,
		Message:            "Desired state reached",
		ObservedGeneration: ext.GetGeneration(),
	}

	if err != nil {
		progressingCond.Status = metav1.ConditionTrue
		progressingCond.Reason = ocv1.ClusterExtensionReasonRetrying
		// Unwrap TerminalError to avoid "terminal error:" prefix in message
		progressingCond.Message = errorutil.SanitizeNetworkError(errorutil.UnwrapTerminal(err))
	}

	if errors.Is(err, reconcile.TerminalError(nil)) {
		progressingCond.Status = metav1.ConditionFalse
		// Try to extract a specific reason from the terminal error.
		// If the error was created with NewTerminalError(reason, err), use that reason.
		// Otherwise, fall back to the generic "Blocked" reason.
		if reason, ok := errorutil.ExtractTerminalReason(err); ok {
			progressingCond.Reason = reason
		} else {
			progressingCond.Reason = ocv1.ClusterExtensionReasonBlocked
		}
	}

	SetStatusCondition(&ext.Status.Conditions, progressingCond)
}
