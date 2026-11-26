/*
Copyright 2026.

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

package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	// ClusterObjectDeploymentKind is the kind of the ClusterObjectDeployment API.
	ClusterObjectDeploymentKind = "ClusterObjectDeployment"

	// ClusterObjectDeploymentTypeProgressing reports the rollout of the current
	// spec.template, even before a corresponding ClusterObjectSet exists.
	ClusterObjectDeploymentTypeProgressing = "Progressing"
	// ClusterObjectDeploymentTypeReady reports whether the latest desired
	// rollout has completed and its objects are currently at the desired state.
	ClusterObjectDeploymentTypeReady = "Ready"

	// ClusterObjectDeploymentReasonNewRevisionProgressing reports that a new
	// revision is being created or adopted, or that the latest revision is
	// rolling out.
	ClusterObjectDeploymentReasonNewRevisionProgressing = "NewRevisionProgressing"
	// ClusterObjectDeploymentReasonNewRevisionCompleted reports that the latest
	// revision has completed its rollout.
	ClusterObjectDeploymentReasonNewRevisionCompleted = "NewRevisionCompleted"
	// ClusterObjectDeploymentReasonProgressDeadlineExceeded reports that the latest
	// revision did not complete its rollout within spec.progressDeadlineMinutes.
	ClusterObjectDeploymentReasonProgressDeadlineExceeded = "ProgressDeadlineExceeded"
	// ClusterObjectDeploymentReasonPreconditionsNotMet reports that the latest
	// revision is waiting on preconditions that are not yet met.
	ClusterObjectDeploymentReasonPreconditionsNotMet = "PreconditionsNotMet"
	// ClusterObjectDeploymentReasonObjectCollision reports that objects in the
	// latest revision are owned by another controller or already exist.
	ClusterObjectDeploymentReasonObjectCollision = "ObjectCollision"
	// ClusterObjectDeploymentReasonInvalidSpecification reports that the revision
	// content is invalid: either spec.template.metadata contains labels or
	// annotations that are not valid on a ClusterObjectSet, or objects in the
	// latest revision are invalid. In both cases, correct spec.template to resume.
	ClusterObjectDeploymentReasonInvalidSpecification = "InvalidSpecification"
	// ClusterObjectDeploymentReasonNewRevisionPending reports that the latest
	// desired rollout has no revision yet or that revision has not completed.
	ClusterObjectDeploymentReasonNewRevisionPending = "NewRevisionPending"
	// ClusterObjectDeploymentReasonAllObjectsReady reports that the latest
	// desired revision has completed and is currently ready.
	ClusterObjectDeploymentReasonAllObjectsReady = "AllObjectsReady"
	// ClusterObjectDeploymentReasonObjectsNotReady reports that the latest
	// desired revision has completed but is not currently ready and does not
	// report Blocked or ObjectCollision.
	ClusterObjectDeploymentReasonObjectsNotReady = "ObjectsNotReady"
	// ClusterObjectDeploymentReasonBlocked reports that the latest desired
	// revision has recorded rollout completion and now reports Ready=False
	// with reason Blocked.
	ClusterObjectDeploymentReasonBlocked = "Blocked"
	// ClusterObjectDeploymentReasonOwnerConflict reports that the newest active revision
	// in the deployment's group is controlled by another controller.
	ClusterObjectDeploymentReasonOwnerConflict = "OwnerConflict"
	// ClusterObjectDeploymentReasonUnmanagedRevision reports that the newest active
	// revision in the deployment's group has no controller owner and was not created by
	// this controller.
	ClusterObjectDeploymentReasonUnmanagedRevision = "UnmanagedRevision"
)

// ClusterObjectDeploymentSpec defines the mutable desired state of a deployment:
// a rollout policy and the template for new revisions.
type ClusterObjectDeploymentSpec struct {
	// revisionHistoryLimit is the maximum number of archived revisions to
	// retain for inspecting rollout history. Active revisions are never
	// deleted and do not count against this limit. When more archived revisions exist
	// than this limit, the oldest ones are deleted once they have finished tearing
	// down. Archived revisions cannot be reactivated; to return to earlier content,
	// set spec.template to that content, which creates a new revision.
	//
	// A value of 0 retains no archived revisions. The minimum is 0, the maximum
	// is 50, and the default is 5.
	//
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=50
	// +kubebuilder:default=5
	// +optional
	RevisionHistoryLimit *int32 `json:"revisionHistoryLimit,omitempty"`

	// progressDeadlineMinutes is the maximum number of minutes a revision may take
	// to roll out, measured from the ClusterObjectSet's creation timestamp. Time
	// spent waiting for the ClusterObjectSet to be created is not counted. The
	// deadline covers all phases together; completing a phase does not reset it.
	// Once a revision has completed, the deadline no longer applies, even if it
	// later becomes unhealthy. When omitted, no deadline is enforced. The minimum
	// period is 1 minute, and the maximum is 720 minutes (12 hours).
	//
	// The deadline is rollout policy, not revision content: changing it does not
	// create a new revision and applies immediately to the latest active revision.
	//
	// +kubebuilder:validation:Minimum:=1
	// +kubebuilder:validation:Maximum:=720
	// +optional
	// <opcon:experimental>
	ProgressDeadlineMinutes int32 `json:"progressDeadlineMinutes,omitempty"`

	// template is the desired content of each new revision (a revision is a
	// ClusterObjectSet object). Changes to template create a new revision;
	// existing revisions remain immutable.
	// +required
	Template ClusterObjectDeploymentTemplate `json:"template,omitzero"`
}

// ClusterObjectDeploymentTemplate describes the caller-controlled part of a revision.
type ClusterObjectDeploymentTemplate struct {
	// metadata contains labels and annotations propagated to each revision
	// created from this template. The labels
	// olm.operatorframework.io/template-hash and app.kubernetes.io/managed-by are
	// reserved; the controller always sets their values on each revision. Changes to
	// metadata create a new revision.
	// +optional
	Metadata ClusterObjectDeploymentTemplateMetadata `json:"metadata,omitzero"`

	// spec contains the desired revision content. Group, revision, lifecycle state,
	// and ownership are assigned by the controller and cannot be set here.
	// +required
	Spec ClusterObjectDeploymentTemplateSpec `json:"spec,omitzero"`
}

// ClusterObjectDeploymentTemplateMetadata contains labels and annotations
// propagated to each ClusterObjectSet revision created from the template.
// At least one of labels or annotations must be set.
// +kubebuilder:validation:MinProperties=1
type ClusterObjectDeploymentTemplateMetadata struct {
	// labels is an optional set of key/value pairs propagated to each revision's
	// metadata. When set, it must contain between 1 and 32 entries. Keys and values
	// must be valid Kubernetes labels; invalid labels are reported on the Progressing
	// condition with reason InvalidSpecification and block new revisions until
	// corrected. The labels olm.operatorframework.io/template-hash and
	// app.kubernetes.io/managed-by are reserved; values set for them are ignored
	// and the controller's values are always used.
	// +optional
	// +kubebuilder:validation:MinProperties=1
	// +kubebuilder:validation:MaxProperties=32
	Labels map[string]string `json:"labels,omitempty"`

	// annotations is an optional set of key/value pairs propagated to each
	// revision's metadata. When set, it must contain between 1 and 32 entries. Keys
	// and the total size must satisfy the Kubernetes annotation rules; invalid
	// annotations are reported on the Progressing condition with reason
	// InvalidSpecification and block new revisions until corrected.
	// +optional
	// +kubebuilder:validation:MinProperties=1
	// +kubebuilder:validation:MaxProperties=32
	Annotations map[string]string `json:"annotations,omitempty"`
}

// ClusterObjectDeploymentTemplateSpec contains mutable ClusterObjectSet content.
type ClusterObjectDeploymentTemplateSpec struct {
	// ClusterObjectSetContent holds the mutable revision content that is
	// propagated to each ClusterObjectSet created from this template. Changes
	// to these fields create a new revision; existing revisions remain immutable.
	ClusterObjectSetContent `json:",inline"`
}

// ClusterObjectDeploymentStatus reports rollout progress.
type ClusterObjectDeploymentStatus struct {
	// conditions describes the rollout state and readiness of the deployment.
	//
	// Progressing tracks the rollout of the current spec.template, even before
	// a corresponding ClusterObjectSet exists. Once that ClusterObjectSet
	// records status.completedAt, Progressing no longer changes for that rollout.
	//   - True, NewRevisionProgressing: a new revision is being created or
	//     adopted, or the latest revision is rolling out. The message says which. If
	//     creating or adopting a revision fails, the controller keeps retrying.
	//   - False, NewRevisionCompleted: the latest revision has completed its
	//     rollout. Completion remains recorded even if the revision later
	//     becomes unhealthy.
	//   <opcon:experimental:description>
	//   - False, ProgressDeadlineExceeded: the latest revision did not complete its
	//     rollout within spec.progressDeadlineMinutes.
	//   </opcon:experimental:description>
	//   - True, PreconditionsNotMet: a prerequisite for the latest revision is
	//     not satisfied, such as required permissions or the target namespace
	//     being absent. The controller keeps retrying.
	//   - False, ObjectCollision: objects in the latest revision are owned by
	//     another controller or already exist. The collision must be resolved.
	//   - False, InvalidSpecification: the revision content is invalid, either
	//     because spec.template.metadata contains labels or annotations that are
	//     not valid on a ClusterObjectSet, or because one or more objects in the
	//     latest revision are invalid, for example a Deployment with an invalid
	//     selector. In both cases, correct spec.template to resume.
	//   - False, OwnerConflict: the newest active ClusterObjectSet in this deployment's
	//     group is controlled by another controller. No new revision is created while
	//     the conflict persists.
	//   - False, UnmanagedRevision: the newest active ClusterObjectSet in this
	//     deployment's group has no controller owner and was not created by this
	//     controller. Remove it, or restore its
	//     app.kubernetes.io/managed-by=object-controller label, to resume.
	//
	// Ready reports whether the latest desired rollout has completed and its
	// objects are currently at the desired state. It tracks rollout convergence,
	// not application availability during an upgrade. An older revision's
	// readiness does not affect this condition.
	//   - False, NewRevisionPending: the revision for the latest desired rollout
	//     has not been created or has not yet recorded status.completedAt. See
	//     Progressing for rollout details, including blockers.
	//   - True, AllObjectsReady: that revision has recorded status.completedAt
	//     and its Ready condition is True.
	//   - False, ObjectsNotReady: that revision has recorded status.completedAt,
	//     but its current readiness is not established and neither Blocked nor
	//     ObjectCollision applies. This includes drift, probes that are not
	//     passing, and other non-ready reasons such as Superseded.
	//   - False, Blocked: that revision has recorded status.completedAt and
	//     reports Ready=False with reason Blocked.
	//   - False, ObjectCollision: that revision has recorded status.completedAt
	//     and reports Ready=False with reason ObjectCollision.
	//
	// After completion, the revision's current Ready condition determines the
	// result. Individual phase states and managementScope do not establish
	// deployment readiness.
	//
	// +optional
	// +listType=map
	// +listMapKey=type
	// +patchStrategy=merge
	// +patchMergeKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"` //nolint:kubeapilinter // This CRD uses structural list-map validation, not protobuf serialization.
}

// +genclient
// +genclient:nonNamespaced
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,shortName=cod
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name=Ready,type=string,JSONPath=`.status.conditions[?(@.type=='Ready')].status`
// +kubebuilder:printcolumn:name=Progressing,type=string,JSONPath=`.status.conditions[?(@.type=='Progressing')].status`
// +kubebuilder:printcolumn:name=Age,type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 52 && self.metadata.name.matches('^[a-z]([a-z0-9-]*[a-z0-9])?$')",message="name must be 1 to 52 lowercase alphanumeric or hyphen characters, starting with a letter and ending with an alphanumeric character"

// ClusterObjectDeployment is a cluster-scoped API that manages mutable desired
// content as an ordered sequence of immutable revisions. Each revision is a
// ClusterObjectSet object, created from the deployment's template; changing the
// template creates a new revision that replaces the previous one.
type ClusterObjectDeployment struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is the standard object's metadata. The name must be 1 to 52 lowercase
	// alphanumeric or hyphen characters, start with a letter, and end with an
	// alphanumeric character. It is used as the group of each ClusterObjectSet
	// revision, whose names are <name>-<revision>.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// spec defines the desired state of the deployment: the revision template and
	// the rollout policy.
	// +required
	Spec ClusterObjectDeploymentSpec `json:"spec,omitzero"`

	// status is the most recently observed state of the deployment.
	// +optional
	Status ClusterObjectDeploymentStatus `json:"status,omitzero"` //nolint:kubeapilinter // OpenShift APIs use value structs with omitzero for optional status.
}

// +kubebuilder:object:root=true

// ClusterObjectDeploymentList contains ClusterObjectDeployment objects.
type ClusterObjectDeploymentList struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is the standard list metadata.
	// +optional
	metav1.ListMeta `json:"metadata,omitempty"`

	// items is the list of deployments.
	// +required
	Items []ClusterObjectDeployment `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(GroupVersion, &ClusterObjectDeployment{}, &ClusterObjectDeploymentList{})
		return nil
	})
}
