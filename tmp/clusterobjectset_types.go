/*
Copyright 2024.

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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	ClusterObjectSetKind = "ClusterObjectSet"

	// ClusterObjectSetMaxRevision is the largest revision whose canonical name fits
	// in a 63-character label value with a 52-character group and a separating hyphen.
	// Keep the revision validation maximum below in sync with this value.
	ClusterObjectSetMaxRevision int64 = 9999999999

	// Condition Types
	ClusterObjectSetTypeReady = "Ready"

	// Condition Reasons
	ClusterObjectSetReasonPending         = "Pending"
	ClusterObjectSetReasonArchived        = "Archived"
	ClusterObjectSetReasonArchiving       = "Archiving"
	ClusterObjectSetReasonObjectsNotReady = "ObjectsNotReady"
	ClusterObjectSetReasonSuperseded      = "Superseded"
	ClusterObjectSetReasonObjectCollision = "ObjectCollision"
	ClusterObjectSetReasonBlocked         = "Blocked"
	ClusterObjectSetReasonAllObjectsReady = "AllObjectsReady"
)

// ClusterObjectSetSpec defines the desired state of ClusterObjectSet.
// The content fields (phases, collisionProtection) are
// immutable from creation and may only be changed by creating a replacement
// ClusterObjectSet.
// +kubebuilder:validation:XValidation:rule="self.phases == oldSelf.phases",message="phases is immutable"
// +kubebuilder:validation:XValidation:rule="self.collisionProtection == oldSelf.collisionProtection",message="collisionProtection is immutable"
type ClusterObjectSetSpec struct {
	// group is a required, immutable identifier that links related
	// ClusterObjectSets together. ClusterObjectSets in the same group form a
	// sequence ordered by spec.revision, regardless of owner references.
	//
	// A recognized sibling is another ClusterObjectSet with the same spec.group,
	// spec.lifecycleState set to Active, and no metadata.deletionTimestamp.
	// Both older and newer ClusterObjectSets in the group can qualify.
	//
	// The value must be a DNS-1123 subdomain of 1 to 52 characters: dot-separated
	// segments containing only lowercase letters, digits, and hyphens, each
	// starting and ending with a letter or digit. The 52-character limit leaves
	// room for the hyphen and revision number in metadata.name.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=52
	// +kubebuilder:validation:XValidation:rule=`!format.dns1123Subdomain().validate(self).hasValue()`,message="group must be a valid DNS-1123 subdomain"
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="group is immutable"
	Group string `json:"group,omitempty"`

	// lifecycleState specifies the lifecycle state of the ClusterObjectSet.
	//
	// When set to "Active", the ClusterObjectSet is actively managed and reconciled.
	// When set to "Archived", the ClusterObjectSet is inactive and any resources not managed by a subsequent ClusterObjectSet are deleted.
	// The ClusterObjectSet is removed from the owner list of all objects previously under management.
	// All objects that did not transition to a succeeding ClusterObjectSet are deleted.
	//
	// Once a ClusterObjectSet is set to "Archived", it cannot be un-archived.
	//
	// More than one ClusterObjectSet may be "Active" during a rollout. For ClusterObjectSets owned
	// by a ClusterObjectDeployment, its controller requests archival of older
	// active ClusterObjectSets based on a newer owned, active ClusterObjectSet's recorded rollout
	// completion, even if that newer ClusterObjectSet is no longer Ready.
	// Standalone callers are responsible for setting lifecycleState to "Archived".
	//
	// +required
	// +kubebuilder:validation:XValidation:rule="oldSelf == 'Active' || oldSelf == 'Archived' && oldSelf == self", message="cannot un-archive"
	LifecycleState ClusterObjectSetLifecycleState `json:"lifecycleState,omitempty"`

	// revision is a required, immutable sequence number identifying a specific
	// ClusterObjectSet within a sequence of related ClusterObjectSets.
	//
	// The revision field must be an integer from 1 to 9999999999, inclusive.
	// Each ClusterObjectSet in the same group must have a unique revision number.
	//
	// +required
	// +kubebuilder:validation:Minimum:=1
	// +kubebuilder:validation:Maximum:=9999999999
	// +kubebuilder:validation:XValidation:rule="self == oldSelf", message="revision is immutable"
	Revision int64 `json:"revision,omitempty"`

	ClusterObjectSetContent `json:",inline"`
}

// ClusterObjectSetContent holds the object set's content: its phases and the
// default collision protection.
type ClusterObjectSetContent struct {
	// phases is a required, ordered list of phases that group objects to be applied together.
	//
	// All objects in a phase are applied in no particular order.
	// The ClusterObjectSet advances only when the current phase is complete:
	// there are no blockers, and every object this ClusterObjectSet is still
	// responsible for applying is under its control and matches its desired
	// manifest. All configured progression probes must also pass, including
	// probes for objects handed off to a recognized sibling (see spec.group).
	// Objects without configured probes have no probe requirement.
	// Phases are torn down in reverse order. Phase order is immutable in a ClusterObjectSet;
	// changing the order in a ClusterObjectDeployment template creates a new revision.
	//
	// Each phase in the list must have a unique name. The maximum number of phases is 20.
	//
	// Server-side apply treats the entire list, including all phase contents, as one field.
	// Apply clients must supply the complete desired list; phases are not merged by name.
	// Different field managers cannot independently manage phases or nested object fields.
	// A differing apply from another manager conflicts unless ownership is forced;
	// forcing ownership replaces the list and can overwrite another manager's changes.
	//
	// For standalone ClusterObjectDeployments, keep the complete template in one
	// authoritative configuration and combine contributions before applying it.
	// For ClusterExtension-managed deployments, operator-controller generates and applies
	// the complete template with forced ownership. For example, an administrator's added
	// platform-policy phase is removed by a subsequent operator-controller apply.
	// Manage such policy separately from the generated deployment template.
	// The CE, COD, and COS controllers write different resources or fields in the normal
	// install flow, so atomic phases do not create ownership conflicts between them.
	//
	// Changing an existing CRD from map-list to atomic-list semantics changes ownership
	// granularity. Clients that previously managed separate phases can encounter conflicts
	// and must coordinate ownership of the complete list. These semantics concern the
	// phase declaration, not the field ownership rules of objects deployed by a revision.
	//
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:XValidation:rule="self.all(phase, self.filter(other, other.name == phase.name).size() == 1)",message="phase names must be unique"
	// +listType=atomic
	// +required
	Phases []ClusterObjectSetPhase `json:"phases,omitempty"`

	// collisionProtection is a required field that specifies the default collision protection
	// strategy for all objects in this content. Individual phases or objects can override this value.
	//
	// This value is used as the default for any phase or object that does not explicitly specify
	// its own collisionProtection. The resolution order is object, then phase, then content.
	//
	// +required
	CollisionProtection CollisionProtection `json:"collisionProtection,omitempty"`
}

// ProbeType defines the type of object probe.
// +enum
type ProbeType string

const (
	ProbeTypeConditionEqual ProbeType = "ConditionEqual"
	ProbeTypeCEL            ProbeType = "CEL"
)

// Probe is a discriminated union defining a check for an object, for example
// that the object reports a desired status.
// +union
// +kubebuilder:validation:XValidation:rule="self.type == 'ConditionEqual' ?has(self.conditionEqual) : !has(self.conditionEqual)",message="conditionEqual is required when type is ConditionEqual, and forbidden otherwise"
// +kubebuilder:validation:XValidation:rule="self.type == 'CEL' ?has(self.cel) : !has(self.cel)",message="cel is required when type is CEL, and forbidden otherwise"
type Probe struct {
	// type is a required field which specifies the type of object probe to use.
	//
	// The allowed probe types are "ConditionEqual" and "CEL".
	//
	// When set to "ConditionEqual", the probe checks objects that have reached a condition of specified type and status.
	// When set to "CEL", the probe evaluates a boolean CEL rule against the object.
	//
	// +unionDiscriminator
	// +kubebuilder:validation:Enum=ConditionEqual;CEL
	// +required
	Type ProbeType `json:"type,omitempty"`

	// conditionEqual checks the requested condition in the object's status.conditions.
	// The probe result is True when the matching condition's status equals the
	// configured status, and False when it does not. Missing or malformed condition
	// lists, unreadable condition entries, or a missing requested condition produce
	// Unknown. If the matching condition has an integer observedGeneration that
	// differs from metadata.generation, the result is Unknown. An absent
	// observedGeneration does not by itself prevent the probe from passing.
	// Required when type is "ConditionEqual", and forbidden otherwise.
	//
	// +unionMember
	// +optional
	ConditionEqual ConditionEqualProbe `json:"conditionEqual,omitzero"`

	// cel contains a boolean CEL rule evaluated against the object's live state.
	// A False result reports the configured message; an evaluation error produces
	// Unknown and reports the error instead. Compilation and boolean result-type
	// checking occur before evaluation, not during CR admission.
	// Required when type is "CEL", and forbidden otherwise.
	// +unionMember
	// +optional
	CEL ProbeCELSpec `json:"cel,omitzero"`
}

// ProbeCELSpec uses Common Expression Language (CEL) to probe an object.
// CEL rules must evaluate to a boolean to be valid. The variable self refers to
// the live Kubernetes object being probed, including its status.
// See:
// https://kubernetes.io/docs/reference/using-api/cel
// https://github.com/google/cel-go
type ProbeCELSpec struct {
	// rule is the CEL expression to evaluate. The dynamically typed variable self
	// refers to the live Kubernetes object being probed, including its status.
	//
	// The controller compiles and type-checks rule before evaluation. Its inferred
	// result type must be boolean; compilation failures and non-boolean result types
	// are invalid configuration. CR admission validates only the configuration's
	// structure and string bounds, not CEL syntax or types.
	//
	// True passes the probe. False fails it and reports message. An evaluation
	// error, such as an unguarded missing-field access, produces Unknown and reports
	// the error instead of message.
	//
	// See https://kubernetes.io/docs/reference/using-api/cel and
	// https://github.com/google/cel-go.
	// +kubebuilder:example="self.metadata.name == \"Hans\""
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	// +required
	Rule string `json:"rule,omitempty"`

	// message is the human-readable explanation reported only when rule evaluates
	// to False. Evaluation errors produce Unknown and report the error instead.
	// Consumers must not parse this message.
	// +kubebuilder:example="Object must be named Hans"
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	// +required
	Message string `json:"message,omitempty"`
}

// ConditionEqualProbe defines the condition type and status required for the probe to succeed.
type ConditionEqualProbe struct {
	// type sets the expected condition type, i.e. "Ready".
	//
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=200
	// +required
	Type string `json:"type,omitempty"`

	// status sets the expected condition status.
	//
	// Allowed values are "True" and "False".
	//
	// +kubebuilder:validation:Enum=True;False
	// +required
	Status string `json:"status,omitempty"`
}

// ClusterObjectSetLifecycleState specifies the lifecycle state of the ClusterObjectSet.
// +kubebuilder:validation:Enum=Active;Archived
type ClusterObjectSetLifecycleState string

const (
	// ClusterObjectSetLifecycleStateActive / "Active" is the default lifecycle state.
	ClusterObjectSetLifecycleStateActive ClusterObjectSetLifecycleState = "Active"
	// ClusterObjectSetLifecycleStateArchived / "Archived" archives the ClusterObjectSet for historical or auditing purposes.
	// The ClusterObjectSet is removed from the owner list of all other objects previously under management and all objects
	// that did not transition to a succeeding ClusterObjectSet are deleted.
	ClusterObjectSetLifecycleStateArchived ClusterObjectSetLifecycleState = "Archived"
)

// ClusterObjectSetPhase represents a group of objects applied together.
// See spec.phases for the requirements for completing a phase.
type ClusterObjectSetPhase struct {
	// name is a required identifier for this phase.
	//
	// phase names must follow the DNS label standard as defined in [RFC 1123].
	// They must contain only lowercase alphanumeric characters or hyphens (-),
	// start and end with an alphanumeric character, and be no longer than 63 characters.
	//
	// Common phase names include: namespaces, policies, rbac, crds, storage, deploy, publish.
	//
	// [RFC 1123]: https://tools.ietf.org/html/rfc1123
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:XValidation:rule=`!format.dns1123Label().validate(self).hasValue()`,message="the value must consist of only lowercase alphanumeric characters and hyphens, and must start and end with an alphanumeric character."
	Name string `json:"name,omitempty"`

	// objects is a required list of all Kubernetes objects that belong to this phase.
	//
	// All objects in this list are applied to the cluster in no particular order. The maximum number of objects per phase is 50.
	// +required
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=50
	Objects []ClusterObjectSetObject `json:"objects"`

	// collisionProtection specifies the default collision protection strategy for all objects
	// in this phase. Individual objects can override this value.
	//
	// When set, this value is used as the default for any object in this phase that does not
	// explicitly specify its own collisionProtection.
	//
	// When omitted, objects in this phase that do not specify their own collisionProtection inherit the
	// enclosing spec default: the ClusterObjectSet's .spec.collisionProtection or, for a
	// ClusterObjectDeployment, the .spec.template.spec.collisionProtection.
	//
	// +optional
	CollisionProtection CollisionProtection `json:"collisionProtection,omitempty"`
}

// ObjectType defines the type of objects provided in the Objects set.
// +kubebuilder:validation:Enum=InlineManifest;ObjectArchiveRef
type ObjectType string

const (
	ObjectTypeInlineManifest   ObjectType = "InlineManifest"
	ObjectTypeObjectArchiveRef ObjectType = "ObjectArchiveRef"
)

// ClusterObjectSetObject represents a Kubernetes object to be applied as part
// of a phase, along with its progression probes and collision protection settings.
//
// Exactly one of inlineManifest or objectArchiveRef must be set.
//
// +union
// +kubebuilder:validation:XValidation:rule="self.type == 'InlineManifest' ?has(self.inlineManifest) : !has(self.inlineManifest)",message="inlineManifest is required when type is InlineManifest, and forbidden otherwise"
// +kubebuilder:validation:XValidation:rule="self.type == 'ObjectArchiveRef' ?has(self.objectArchiveRef) : !has(self.objectArchiveRef)",message="objectArchiveRef is required when type is ObjectArchiveRef, and forbidden otherwise"
type ClusterObjectSetObject struct {
	// type is a required field which specifies the type of object to use.
	//
	// The allowed object types are "InlineManifest" and "ObjectArchiveRef".
	//
	// When set to "InlineManifest", object manifests are supplied inline, as valid Kubernetes resources with apiVersion, kind, and metadata fields.
	// When set to "ObjectArchiveRef", the archive name and entry identity select
	// an object manifest in a ClusterObjectArchive.
	//
	// +unionDiscriminator
	// +required
	Type ObjectType `json:"type,omitempty"`

	// inlineManifest is an optional embedded Kubernetes object to be applied.
	//
	// Exactly one of inlineManifest or objectArchiveRef must be set.
	//
	// This object must be a valid Kubernetes resource with apiVersion, kind, and metadata fields.
	//
	// +kubebuilder:validation:EmbeddedResource
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:XValidation:rule="has(self.apiVersion) && has(self.kind) && has(self.metadata)",message="inlineManifest must be a valid Kubernetes resource with apiVersion, kind, and metadata"
	// +kubebuilder:validation:XValidation:rule="self.apiVersion != '' && self.kind != ''",message="apiVersion and kind must be non-empty"
	// +kubebuilder:validation:XValidation:rule="has(self.metadata.name) && self.metadata.name != ''",message="metadata.name is required"
	// +unionMember
	// +optional
	InlineManifest unstructured.Unstructured `json:"inlineManifest,omitempty,omitzero"`

	// objectArchiveRef is an optional reference to an object manifest within a
	// ClusterObjectArchive.
	//
	// Exactly one of inlineManifest or objectArchiveRef must be set.
	//
	// +unionMember
	// +optional
	ObjectArchiveRef ObjectArchiveSourceRef `json:"objectArchiveRef,omitzero"`

	// progressionProbes is an optional list of checks evaluated against this
	// object's live state, whether the object was provided inline or referenced
	// from a ClusterObjectArchive. All configured probes must pass for the object
	// to satisfy its progression requirements. Failed or unknown results block
	// advancement to later phases. When omitted, the object has no progression
	// checks; this does not establish application availability. Each object may
	// specify at most 20 probes.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +listType=atomic
	// +optional
	ProgressionProbes []Probe `json:"progressionProbes,omitempty"`

	// collisionProtection controls whether the operator can adopt and modify objects
	// that already exist on the cluster.
	//
	// Allowed values are: "Prevent", "IfNoController", and "None".
	//
	// When set to "Prevent", the operator only manages objects it created itself.
	// This prevents ownership collisions.
	//
	// When set to "IfNoController", the operator can adopt and modify pre-existing objects
	// that are not owned by another controller.
	// This is useful for taking over management of manually-created resources.
	//
	// When set to "None", the operator can adopt and modify any pre-existing object, even if
	// owned by another controller.
	// Use this setting with extreme caution as it may cause multiple controllers to fight over
	// the same resource, resulting in increased load on the API server and etcd.
	//
	// When omitted, the value is inherited from the phase, then spec.
	//
	// +optional
	CollisionProtection CollisionProtection `json:"collisionProtection,omitempty"`
}

// ObjectArchiveSourceRef identifies one object manifest within a
// ClusterObjectArchive by the archive's name and the manifest's target identity.
type ObjectArchiveSourceRef struct {
	// name is the name of the referenced ClusterObjectArchive.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:XValidation:rule=`!format.dns1123Subdomain().validate(self).hasValue()`,message="the value must consist of only lowercase alphanumeric characters, hyphens, and dots, and must start and end with an alphanumeric character."
	Name string `json:"name,omitempty"`

	// objectRef identifies the desired object manifest within the referenced
	// ClusterObjectArchive by its target identity: apiVersion, kind, name, and
	// namespace. The archive must contain exactly one manifest with that
	// identity. Omitted and empty namespaces are treated as equal. Admission
	// does not resolve the reference.
	//
	// If no manifest matches, or multiple manifests match, the controller
	// does not select a manifest. The affected phase reports Blocked with a
	// message that identifies the archive and target identity and distinguishes
	// no match from multiple matches.
	//
	// +required
	ObjectRef ObjectRef `json:"objectRef,omitzero"`
}

// ObjectRef identifies an object manifest within a referenced
// ClusterObjectArchive by its target identity: apiVersion, kind, name, and
// namespace. Field names and validation mirror the target-identity fields
// of the archive's stored manifests.
type ObjectRef struct {
	// apiVersion is the required API version of the referenced object
	// manifest, for example "v1" or "apps/v1". It must match the apiVersion
	// of the selected archive entry.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=317
	// +kubebuilder:validation:XValidation:rule=`self.matches('^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?[a-z]([-a-z0-9]*[a-z0-9])?$')`,message="apiVersion must be a version or group/version"
	APIVersion string `json:"apiVersion,omitempty"`

	// kind is the required kind of the referenced object manifest, for
	// example "ConfigMap". It must match the kind of the selected archive entry.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:XValidation:rule=`self.matches('^[a-zA-Z]([-a-zA-Z0-9]*[a-zA-Z0-9])?$')`,message="kind must start with a letter and contain only letters, digits, or hyphens, ending with an alphanumeric character"
	Kind string `json:"kind,omitempty"`

	// name is the required metadata.name of the referenced object manifest.
	// It must match the name of the selected archive entry.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:XValidation:rule=`self != "." && self != ".." && !self.contains("/") && !self.contains("%")`,message="name must not be '.', '..', or contain '/' or '%'"
	Name string `json:"name,omitempty"`

	// namespace is the metadata.namespace of the referenced object manifest.
	// When omitted, it identifies a cluster-scoped entry; omitted and empty
	// namespaces identify the same entry. Nonempty values must be lowercase
	// DNS labels of at most 63 characters. Namespaced objects must declare
	// their namespace explicitly.
	//
	// +optional
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:XValidation:rule=`self == "" || !format.dns1123Label().validate(self).hasValue()`,message="namespace must be empty or a valid lowercase DNS label"
	Namespace string `json:"namespace,omitempty"`
}

// CollisionProtection specifies if and how ownership collisions are prevented.
// +kubebuilder:validation:Enum=Prevent;IfNoController;None
type CollisionProtection string

const (
	// CollisionProtectionPrevent prevents owner collisions entirely
	// by only allowing to work with objects itself has created.
	CollisionProtectionPrevent CollisionProtection = "Prevent"
	// CollisionProtectionIfNoController allows to patch and override
	// objects already present if they are not owned by another controller.
	CollisionProtectionIfNoController CollisionProtection = "IfNoController"
	// CollisionProtectionNone allows to patch and override objects
	// already present and owned by other controllers.
	// Be careful! This setting may cause multiple controllers to fight over a resource,
	// causing load on the API server and etcd.
	CollisionProtectionNone CollisionProtection = "None"
)

// ClusterObjectSetStatus defines the observed state of a ClusterObjectSet.
//
// The completedAt removal guard lives here at the parent level because a
// field-level transition rule is skipped when the field is absent from an
// update, which would otherwise allow the timestamp to be cleared and re-set.
//
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.completedAt) || has(self.completedAt)",message="completedAt cannot be removed once set"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.phases) || oldSelf.phases.all(p, (!has(p.contentDigest) && !has(p.completedAt)) || (has(self.phases) && self.phases.exists(n, n.name == p.name)))",message="phases with recorded contentDigest or completedAt cannot be removed"
type ClusterObjectSetStatus struct {
	// conditions is an optional list of status conditions describing the state of the
	// ClusterObjectSet.
	//
	// Ready is True when the ClusterObjectSet controls every object declared in
	// its spec, each object's live state matches its desired manifest, and all
	// configured progression probes pass. An object with no configured probes
	// has no probe requirement. False means a readiness requirement is not
	// currently met; the reason explains why. Unknown is the initial state,
	// before the first reconciliation has evaluated the ClusterObjectSet.
	//   - Unknown with reason Pending: the ClusterObjectSet has not yet been evaluated (initial state, set when the condition is first created).
	//   - True with reason AllObjectsReady: all of the readiness requirements above are met.
	//   - False with reason ObjectsNotReady: one or more objects are not yet
	//     synced or have a progression probe that reports False or Unknown.
	//   - False with reason Superseded: one or more objects are now controlled by
	//     a newer recognized sibling ClusterObjectSet (see spec.group).
	//   - False with reason ObjectCollision: one or more objects are controlled by another owner, or are unowned while collision protection prevents adoption, so this ClusterObjectSet cannot take ownership of them.
	//   - False with reason Blocked: reconciliation cannot proceed because of an
	//     issue such as an unmet precondition or an invalid specification. For
	//     example, referenced content may be unavailable, an archive reference may
	//     not resolve uniquely, required permissions may be missing, or a declared
	//     manifest may fail validation. See the condition message and any
	//     reported phase and object details for the cause. An unmet precondition
	//     may clear without replacing the ClusterObjectSet; invalid declared
	//     content requires a replacement.
	//   - False with reason Archiving: the ClusterObjectSet is being archived and its owned objects are still being torn down.
	//   - False with reason Archived: the ClusterObjectSet has been archived and its objects have been torn down.
	//
	// Rollout completion is recorded separately by status.completedAt.
	//
	// +listType=map
	// +listMapKey=type
	// +optional
	// +patchStrategy=merge
	// +patchMergeKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"` //nolint:kubeapilinter // This CRD uses structural list-map validation, not protobuf serialization.

	// objectCounts reports counts of the ClusterObjectSet's objects by state.
	// total is reported after every reconciliation; all other counts are
	// best-effort summaries of the observations available, not an atomic
	// inventory of live objects, and may be older than conditions.
	// Omitted before the first reconciliation.
	// +optional
	ObjectCounts ObjectCounts `json:"objectCounts,omitzero"`

	// phases reports lifecycle state and per-object details for phases in
	// spec.phases, correlated by name. The content digest pins the initially
	// resolved desired content; it does not describe live cluster state.
	// +kubebuilder:validation:MaxItems=20
	// +listType=map
	// +listMapKey=name
	// +optional
	Phases []ClusterObjectSetPhaseStatus `json:"phases,omitempty"`

	// completedAt is the timestamp at which the ClusterObjectSet was first observed to be
	// ready, meaning it had successfully rolled out and all of its objects passed
	// their probes. It is set once and is immutable thereafter.
	//
	// +kubebuilder:validation:XValidation:rule="self == oldSelf || oldSelf == null",message="completedAt is immutable, once set"
	// +optional
	CompletedAt metav1.Time `json:"completedAt,omitempty,omitzero"`
}

// ObjectCounts reports counts of a ClusterObjectSet's objects by state.
// All counts are best-effort summaries of the observations available, not an
// atomic inventory of live objects. Revision- or phase-level errors may leave
// them unavailable, incomplete, or unchanged from earlier observations.
// See spec.group for the definition of a recognized sibling.
type ObjectCounts struct {
	// total is the number of object declarations across all phases, including
	// phases that fail validation. It remains the declared total during archival
	// and does not decrease as objects are removed. It is reported after every
	// reconciliation, even when errors prevent observation of the objects.
	// Omitted before the first reconciliation; an explicit zero is a reported count.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000
	// +optional
	Total *int64 `json:"total,omitempty"`

	// present is the number of declared objects reported as present.
	// During reconciliation, this includes objects controlled by this
	// ClusterObjectSet or a recognized sibling. Dry-run creations
	// and objects with ownership collisions are excluded.
	// During archival, this counts objects still owned by this ClusterObjectSet and
	// awaiting teardown, including objects in phases waiting for their turn.
	// Objects controlled by another owner are excluded during archival, even if
	// they still exist on the cluster.
	// A reported zero does not establish that every declared object is absent.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000
	// +optional
	Present *int64 `json:"present,omitempty"`

	// synced counts objects that this ClusterObjectSet controls and whose live
	// state matches their desired manifests. Progression probe results do not
	// affect this count: an object can be synced but not ready if a probe is not
	// passing. Objects adopted by newer ClusterObjectSets are excluded, even if
	// their live state still matches the desired manifests.
	// Omitted until observed and during archival, when synchronization is not
	// evaluated. Omission does not imply a zero count.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000
	// +optional
	Synced *int64 `json:"synced,omitempty"`

	// ready is the number of synced objects that pass their progression probes,
	// if any are defined. Omitted until observed and during archival, when
	// readiness is not evaluated. Omission does not imply a zero count.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000
	// +optional
	Ready *int64 `json:"ready,omitempty"`

	// superseded is the number of objects observed under the control of a
	// recognized sibling with a higher .spec.revision. During reconciliation,
	// these objects also count as present, but are not synced. This describes
	// observed ownership, not a cumulative count of transfers.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000
	// +optional
	Superseded *int64 `json:"superseded,omitempty"`

	// colliding is the number of desired objects whose adoption is refused by
	// the configured collision-protection policy. The conflicting resources
	// exist but do not count as present, synced, or superseded.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000
	// +optional
	Colliding *int64 `json:"colliding,omitempty"`
}

// ClusterObjectSetPhaseStatus reports a phase's current lifecycle state and
// per-object details together with its pinned content digest and historical
// completion.
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.completedAt) || has(self.completedAt)",message="completedAt cannot be removed once set"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.contentDigest) || has(self.contentDigest)",message="contentDigest cannot be removed once set"
// +kubebuilder:validation:XValidation:rule="has(self.status) == has(self.lastTransitionTime)",message="status and lastTransitionTime must be set together"
type ClusterObjectSetPhaseStatus struct {
	// name is the phase name matching a phase in spec.phases.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:XValidation:rule=`!format.dns1123Label().validate(self).hasValue()`,message="the value must consist of only lowercase alphanumeric characters and hyphens, and must start and end with an alphanumeric character."
	Name string `json:"name,omitempty"`

	// status summarizes the phase's rollout or teardown state. It is omitted
	// until there is a usable evaluation:
	//   - Pending: apply waits for an earlier phase to complete, ordinary apply
	//     work is still pending, or deletion waits for a later phase to finish
	//     teardown. A phase waiting for an earlier phase may still run preflight
	//     dry-runs and, if they pass, observe ownership and evaluate probes without
	//     persisting changes to its objects.
	//   - Complete: there are no blockers, all objects still in scope for apply
	//     are synced, and all configured progression probes pass.
	//   - Stabilizing: there are no blockers and all objects still in scope for
	//     apply are synced, but at least one progression probe is false or unknown.
	//   - Blocked: the phase cannot proceed because of an issue such as an unmet
	//     precondition, invalid specification, or ownership conflict. See message
	//     and objectDetails for the cause.
	//     This does not imply a terminal failure or a fixed retry policy.
	//   - Archiving: this is the active teardown phase and owned objects remain
	//     to be removed.
	//   - Archived: this ClusterObjectSet's teardown responsibility for the phase
	//     is complete; objects adopted by newer ClusterObjectSets may still exist.
	//
	// Ownership handoff is reported separately in managementScope. Progression
	// probes on transferred objects still count toward phase completion.
	// +optional
	Status PhaseStatus `json:"status,omitempty"`

	// managementScope reports which declared objects remain targets for apply
	// by this ClusterObjectSet after accounting for ownership handoff:
	//   - AllObjects: no object has handed off. All declared objects remain in scope.
	//   - RemainingObjects: some but not all objects have handed off. Only objects
	//     that have not handed off remain in scope.
	//   - NoObjects: every object in a non-empty phase has handed off. No objects
	//     remain in scope for apply by this revision.
	//
	// An object has handed off when a recognized sibling with a higher
	// spec.revision controls it. Scope does not indicate whether the phase can
	// write now or whether preflight and probes run on transferred objects.
	// Omitted when ownership has not been determined or during teardown.
	// +optional
	ManagementScope PhaseManagementScope `json:"managementScope,omitempty"`

	// completedAt is the timestamp when this phase was first observed Complete.
	// Omitted until that observation. Once recorded, it cannot change or be
	// removed, even if the phase later fails its progression probes or is
	// superseded.
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf || oldSelf == null",message="completedAt is immutable, once set"
	CompletedAt metav1.Time `json:"completedAt,omitempty,omitzero"`

	// message provides human-readable context, such as a phase-wide validation
	// failure, content mismatch, or the name of another phase blocking progress.
	// Consumers must not parse this message. At most 1024 characters;
	// longer messages are truncated by the controller.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Message string `json:"message,omitempty"`

	// contentDigest pins the phase's initially resolved desired object content,
	// before controller mutations, in the format "<algorithm>:<hex>". Currently
	// sha256 is the only supported algorithm. Omitted until content is resolved;
	// once recorded, it cannot change or be removed. Matching content permits
	// reconciliation but does not establish live-object synchronization or health.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="contentDigest cannot change once set"
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern=`^[a-z0-9]+:[a-f0-9]+$`
	// +optional
	ContentDigest string `json:"contentDigest,omitempty"`

	// lastTransitionTime is the timestamp when status was first reported or
	// last changed. It is omitted when status is omitted. Changes to message,
	// managementScope, or objectDetails without a status change do not update
	// this timestamp.
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Format=date-time
	LastTransitionTime metav1.Time `json:"lastTransitionTime,omitempty,omitzero"`

	// objectDetails reports per-object facts for objects with current problems or
	// notable ownership; it is not a full object inventory. It reports failures of
	// static preflight validation, phase dry-run, or progression probes (dry-run and
	// probe failures in phases waiting for an earlier phase are excluded). It also
	// reports objects whose adoption is blocked, objects still owned by this
	// revision when managementScope is RemainingObjects, and objects awaiting
	// deletion in the active teardown phase. A transferred object is listed
	// only if it has another reportable fact, such as a failing probe.
	// Entries are removed when those facts no longer apply. When details must be
	// limited, retain failures and objects awaiting deletion before entries
	// whose only fact is Owned. At most 50 entries, matching the maximum objects
	// per phase.
	// +kubebuilder:validation:MaxItems=50
	// +listType=atomic
	// +optional
	ObjectDetails []ObjectStatus `json:"objectDetails,omitempty"`
}

// ObjectStatus reports observed facts about an object with current problems or
// notable ownership. The object may be missing or controlled by a conflicting
// owner; it is not necessarily managed by this ClusterObjectSet. At least one of
// probeResults, ownership, deletion, or validationErrors is set.
// +kubebuilder:validation:XValidation:rule="has(self.probeResults) || has(self.ownership) || has(self.deletion) || has(self.validationErrors)",message="at least one of probeResults, ownership, deletion, or validationErrors must be set"
type ObjectStatus struct {
	// objectRef identifies the declared object by apiVersion, kind, namespace,
	// and name. The object does not have to exist.
	// +required
	ObjectRef ObjectReference `json:"objectRef,omitzero"`

	// probeResults lists results that are not passing, keyed by probe type.
	// Progress is currently the only supported type. Results are not reported
	// for objects in phases waiting for an earlier phase. At most 8 entries.
	// +kubebuilder:validation:MaxItems=8
	// +listType=map
	// +listMapKey=type
	// +optional
	ProbeResults []ObjectProbeResult `json:"probeResults,omitempty"`

	// ownership reports an observed ownership state:
	//   - Owned: the reporting ClusterObjectSet still controls the object in
	//     a phase with managementScope RemainingObjects. The newer revision might
	//     not declare the object, so it is not necessarily waiting for adoption.
	//   - Superseded: the object is controlled by another ClusterObjectSet in the
	//     same group with a higher .spec.revision.
	//   - Conflict: the object exists but this ClusterObjectSet cannot take
	//     ownership of it under the configured collision protection policy.
	//
	// Omitted when none of these states applies.
	// +optional
	Ownership ObjectOwnership `json:"ownership,omitempty"`

	// deletion reports the object's teardown state:
	//   - AwaitingDeletion: the object is owned by this ClusterObjectSet, has been
	//     requested for deletion, and is not yet gone from the cluster.
	//
	// Omitted when the object is not being torn down.
	// +optional
	Deletion ObjectDeletion `json:"deletion,omitempty"`

	// validationErrors contains up to 10 human-readable explanations of why the
	// object failed preflight validation. Consumers must not parse these messages.
	// Static revision validation errors are reported regardless of phase order.
	// Dry-run errors are not reported for phases waiting for an earlier phase.
	// Omitted when the object has no reportable preflight errors.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=10
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=1024
	// +listType=atomic
	// +optional
	ValidationErrors []string `json:"validationErrors,omitempty"`
}

// ObjectReference identifies an object by apiVersion, kind, namespace, and name,
// matching the target identity fields of the declared object manifests.
type ObjectReference struct {
	// apiVersion is the API version of the object, for example "v1" or
	// "apps/v1". It matches the apiVersion of the declared object manifest.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=317
	// +kubebuilder:validation:XValidation:rule=`self.matches('^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?[a-z]([-a-z0-9]*[a-z0-9])?$')`,message="apiVersion must be a version or group/version"
	APIVersion string `json:"apiVersion,omitempty"`

	// kind is the kind of the object, for example "ConfigMap". It matches the
	// kind of the declared object manifest.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:XValidation:rule=`self.matches('^[a-zA-Z]([-a-zA-Z0-9]*[a-zA-Z0-9])?$')`,message="kind must start with a letter and contain only letters, digits, or hyphens, ending with an alphanumeric character"
	Kind string `json:"kind,omitempty"`

	// namespace is the namespace of the object. Omitted for cluster-scoped
	// resources. At most 63 characters (DNS label max).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:XValidation:rule=`!format.dns1123Label().validate(self).hasValue()`,message="the value must consist of only lowercase alphanumeric characters and hyphens, and must start and end with an alphanumeric character."
	// +optional
	Namespace string `json:"namespace,omitempty"`

	// name is the name of the object. Must be between 1 and 253
	// characters (DNS subdomain max).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:XValidation:rule=`self != "." && self != ".." && !self.contains("/") && !self.contains("%")`,message="name must be a valid object name: it may not be '.' or '..' or contain '/' or '%'"
	// +required
	Name string `json:"name,omitempty"`
}

// ObjectProbeResult reports a probe result that is not passing.
type ObjectProbeResult struct {
	// type identifies the category of probe result. Progress is currently the
	// only supported value.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Type ObjectProbeResultType `json:"type,omitempty"`

	// status is the probe result:
	//   - False: the probe evaluated to false.
	//   - Unknown: the probe result could not be determined, for example because
	//     the object's status has not yet been reported or is outdated.
	// +required
	Status ObjectProbeResultStatus `json:"status,omitempty"`

	// messages provides up to 20 human-readable explanations of the result.
	// Consumers must not parse these messages. Messages describe an aggregate
	// result; their number is not the number of failed assertions.
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=1024
	// +listType=atomic
	// +optional
	Messages []string `json:"messages,omitempty"`
}

// ObjectProbeResultType identifies the category of a probe result.
// +kubebuilder:validation:Enum=Progress
type ObjectProbeResultType string

// ObjectProbeResultTypeProgress is the currently supported probe result type.
const ObjectProbeResultTypeProgress ObjectProbeResultType = "Progress"

// ObjectProbeResultStatus is the status of a probe result that is not passing.
// +kubebuilder:validation:Enum=False;Unknown
type ObjectProbeResultStatus string

const (
	// ObjectProbeResultStatusFalse indicates the probe evaluated to false.
	ObjectProbeResultStatusFalse ObjectProbeResultStatus = "False"
	// ObjectProbeResultStatusUnknown indicates the probe result could not be determined.
	ObjectProbeResultStatusUnknown ObjectProbeResultStatus = "Unknown"
)

// ObjectOwnership describes the observed ownership of an object during rollout or handoff.
// +kubebuilder:validation:Enum=Owned;Superseded;Conflict
type ObjectOwnership string

const (
	// ObjectOwnershipOwned indicates that the reporting ClusterObjectSet still
	// controls the object in a phase with managementScope RemainingObjects.
	ObjectOwnershipOwned ObjectOwnership = "Owned"
	// ObjectOwnershipSuperseded indicates the object is controlled by another
	// ClusterObjectSet in the same group with a higher .spec.revision.
	ObjectOwnershipSuperseded ObjectOwnership = "Superseded"
	// ObjectOwnershipConflict indicates the object exists but the ClusterObjectSet
	// cannot take ownership of it under the configured collision protection policy.
	ObjectOwnershipConflict ObjectOwnership = "Conflict"
)

// ObjectDeletion describes an object's teardown state.
// +kubebuilder:validation:Enum=AwaitingDeletion
type ObjectDeletion string

const (
	// ObjectDeletionAwaitingDeletion indicates the object is owned by the
	// ClusterObjectSet, has been requested for deletion, and is not yet gone.
	ObjectDeletionAwaitingDeletion ObjectDeletion = "AwaitingDeletion"
)

// PhaseManagementScope indicates which objects remain targets for apply after ownership handoff.
// +kubebuilder:validation:Enum=AllObjects;RemainingObjects;NoObjects
type PhaseManagementScope string

const (
	// PhaseManagementScopeAllObjects indicates that no object has handed off.
	PhaseManagementScopeAllObjects PhaseManagementScope = "AllObjects"
	// PhaseManagementScopeRemainingObjects indicates that some but not all
	// objects have handed off.
	PhaseManagementScopeRemainingObjects PhaseManagementScope = "RemainingObjects"
	// PhaseManagementScopeNoObjects indicates that every object in a non-empty
	// phase has handed off.
	PhaseManagementScopeNoObjects PhaseManagementScope = "NoObjects"
)

// PhaseStatus describes the current state of a phase in the rollout.
//
// +kubebuilder:validation:Enum=Pending;Complete;Stabilizing;Blocked;Archiving;Archived
type PhaseStatus string

const (
	// PhaseStatusPending indicates that ordinary apply work remains or that
	// apply or deletion is waiting for another phase. A phase waiting to apply
	// can still be evaluated without persisting changes to its objects.
	PhaseStatusPending PhaseStatus = "Pending"

	// PhaseStatusComplete indicates that there are no blockers, all objects
	// still in scope for apply are synced, and all progression probes pass.
	PhaseStatusComplete PhaseStatus = "Complete"

	// PhaseStatusStabilizing indicates that there are no blockers and all
	// objects still in scope for apply are synced, but at least one
	// progression-probe result is false or unknown.
	PhaseStatusStabilizing PhaseStatus = "Stabilizing"

	// PhaseStatusBlocked indicates that the phase cannot proceed because of an
	// issue such as an unmet precondition, invalid specification, or ownership
	// conflict.
	PhaseStatusBlocked PhaseStatus = "Blocked"

	// PhaseStatusArchiving indicates this is the active teardown phase and
	// owned objects remain to be removed.
	PhaseStatusArchiving PhaseStatus = "Archiving"

	// PhaseStatusArchived indicates this ClusterObjectSet's teardown responsibility for
	// the phase is complete. Objects adopted by newer ClusterObjectSets may still exist.
	PhaseStatusArchived PhaseStatus = "Archived"
)

// +genclient
// +genclient:nonNamespaced
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:subresource:status
// +kubebuilder:validation:XValidation:rule="self.metadata.name == '%s-%d'.format([self.spec.group, self.spec.revision])",message="metadata.name must be <spec.group>-<spec.revision>"
// +kubebuilder:selectablefield:JSONPath=`.spec.group`
// +kubebuilder:printcolumn:name="Group",type=string,JSONPath=`.spec.group`
// +kubebuilder:printcolumn:name="Revision",type=integer,JSONPath=`.spec.revision`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=='Ready')].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=='Ready')].reason`
// +kubebuilder:printcolumn:name="Total",type=integer,JSONPath=`.status.objectCounts.total`
// +kubebuilder:printcolumn:name="Present",type=integer,JSONPath=`.status.objectCounts.present`
// +kubebuilder:printcolumn:name="Synced",type=integer,JSONPath=`.status.objectCounts.synced`
// +kubebuilder:printcolumn:name="Superseded",type=integer,JSONPath=`.status.objectCounts.superseded`,priority=1
// +kubebuilder:printcolumn:name="Colliding",type=integer,JSONPath=`.status.objectCounts.colliding`,priority=1
// +kubebuilder:printcolumn:name=Age,type=date,JSONPath=`.metadata.creationTimestamp`

// ClusterObjectSet is a cluster-scoped API that holds an immutable set of
// Kubernetes objects, organized into phases that roll out sequentially. It is
// created standalone, or by a ClusterObjectDeployment controller, which cuts a
// new ClusterObjectSet from its template whenever the template changes;
// ClusterObjectSets sharing a group form the deployment's revision sequence,
// ordered by .spec.revision. The same object can only be managed by a single
// ClusterObjectSet at a time. Ownership of objects is transitioned from one
// ClusterObjectSet to the next as new ones roll out.
//
// For ClusterObjectSets owned by a ClusterObjectDeployment, that deployment's
// controller requests archival of older active ClusterObjectSets once a newer
// owned, non-deleting, active ClusterObjectSet has recorded rollout completion
// in status.completedAt. This decision uses historical completion, not current
// readiness, and does not require the newest ClusterObjectSet to have completed.
// The ClusterObjectSet controller performs teardown when spec.lifecycleState is
// set to "Archived"; it does not request archival of sibling ClusterObjectSets.
// Standalone callers manage archival explicitly. Archived ClusterObjectSets
// owned by a ClusterObjectDeployment may be pruned after teardown according to
// its spec.revisionHistoryLimit.
//
// Set metadata.name explicitly to <spec.group>-<spec.revision>, using decimal
// notation without leading zeros. This ensures revision uniqueness within a group.
// Name generation through metadata.generateName is not supported.
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.status) || has(self.status)",message="status cannot be removed once set"
type ClusterObjectSet struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is the standard object's metadata.
	// More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// spec defines the desired state of the ClusterObjectSet.
	// +required
	Spec ClusterObjectSetSpec `json:"spec,omitzero"`

	// status is optional and defines the observed state of the ClusterObjectSet.
	// objectCounts.total is reported after every reconciliation. All other object
	// counts are best-effort summaries of the observations available, not an
	// atomic inventory of live objects. Revision- or phase-level errors may leave
	// those counts unavailable, incomplete, or unchanged from earlier observations,
	// so they may be older than conditions. A reported zero is not proof that all
	// objects were evaluated.
	// During archival, objectCounts.synced is omitted.
	// Cannot be removed once set; this is to prevent immutable fields such as completedAt
	// from being cleared by an update which omits the status.
	// +optional
	Status ClusterObjectSetStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// ClusterObjectSetList contains a list of ClusterObjectSet
type ClusterObjectSetList struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ListMeta `json:"metadata,omitempty"`

	// items is a required list of ClusterObjectSet objects.
	//
	// +required
	Items []ClusterObjectSet `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(GroupVersion, &ClusterObjectSet{}, &ClusterObjectSetList{})
		return nil
	})
}
