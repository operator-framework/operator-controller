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
	ClusterObjectSetReasonPending              = "Pending"
	ClusterObjectSetReasonArchived             = "Archived"
	ClusterObjectSetReasonArchiving            = "Archiving"
	ClusterObjectSetReasonObjectsNotReady      = "ObjectsNotReady"
	ClusterObjectSetReasonSuperseded           = "Superseded"
	ClusterObjectSetReasonObjectCollision      = "ObjectCollision"
	ClusterObjectSetReasonPreconditionsNotMet  = "PreconditionsNotMet"
	ClusterObjectSetReasonInvalidSpecification = "InvalidSpecification"
	ClusterObjectSetReasonAllObjectsReady      = "AllObjectsReady"
)

// ClusterObjectSetSpec defines the desired state of ClusterObjectSet.
// The content fields (phases, progressionProbes, collisionProtection) are
// immutable from creation and may only be changed by creating a new revision.
// +kubebuilder:validation:XValidation:rule="self.phases == oldSelf.phases",message="phases is immutable"
// +kubebuilder:validation:XValidation:rule="has(self.progressionProbes) == has(oldSelf.progressionProbes) && (!has(self.progressionProbes) || self.progressionProbes == oldSelf.progressionProbes)",message="progressionProbes is immutable"
// +kubebuilder:validation:XValidation:rule="self.collisionProtection == oldSelf.collisionProtection",message="collisionProtection is immutable"
type ClusterObjectSetSpec struct {
	// group is a required, immutable identifier that links related revisions together.
	// All revisions sharing the same group form an ordered sequence, regardless of owner references.
	// The value must be 1 to 52 characters long, start with a lowercase letter,
	// contain only lowercase letters, digits or hyphens, and end with a letter or digit.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=52
	// +kubebuilder:validation:XValidation:rule=`self.matches('^[a-z]([a-z0-9-]*[a-z0-9])?$')`,message="group must start with a lowercase letter, contain only lowercase letters, digits or hyphens, and end with a letter or digit"
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="group is immutable"
	Group string `json:"group,omitempty"`

	// lifecycleState specifies the lifecycle state of the ClusterObjectSet.
	//
	// When set to "Active", the revision is actively managed and reconciled.
	// When set to "Archived", the revision is inactive and any resources not managed by a subsequent revision are deleted.
	// The revision is removed from the owner list of all objects previously under management.
	// All objects that did not transition to a succeeding revision are deleted.
	//
	// Once a revision is set to "Archived", it cannot be un-archived.
	//
	// It is possible for more than one revision to be "Active" simultaneously. This will occur when
	// moving from one revision to another. The old revision will not be set to "Archived" until the
	// new revision has been completely rolled out.
	//
	// +required
	// +kubebuilder:validation:XValidation:rule="oldSelf == 'Active' || oldSelf == 'Archived' && oldSelf == self", message="cannot un-archive"
	LifecycleState ClusterObjectSetLifecycleState `json:"lifecycleState,omitempty"`

	// revision is a required, immutable sequence number identifying a specific
	// ClusterObjectSet within a sequence of related revisions.
	//
	// The revision field must be an integer from 1 to 9999999999, inclusive.
	// Each ClusterObjectSet in the same group must have a unique revision number.
	//
	// +required
	// +kubebuilder:validation:Minimum:=1
	// +kubebuilder:validation:Maximum:=9999999999
	// +kubebuilder:validation:XValidation:rule="self == oldSelf", message="revision is immutable"
	Revision int64 `json:"revision,omitempty"`

	// ClusterObjectSetContent holds the immutable revision content shared with
	// the ClusterObjectDeployment template. Immutability of these fields is
	// enforced at the ClusterObjectSetSpec level, not here, so that the same
	// structure can be embedded mutably in a ClusterObjectDeployment template.
	ClusterObjectSetContent `json:",inline"`
}

// ClusterObjectSetContent holds the revision content shared between
// ClusterObjectSet.spec and a ClusterObjectDeployment's template spec.
type ClusterObjectSetContent struct {
	// phases is a required, ordered list of phases that group objects to be applied together.
	//
	// All objects in a phase are applied in no particular order.
	// The revision progresses to the next phase only after all objects in the current phase pass their readiness probes.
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

	// progressionProbes is an optional field which provides the ability to define custom readiness probes
	// for objects defined within phases. As documented in that field, most kubernetes-native objects
	// within the phases already have some kind of readiness check built-in, but this field allows for checks
	// which are tailored to the objects being rolled out - particularly custom resources.
	//
	// Probes defined within the progressionProbes list will apply to every phase in the revision. However, the probes will only
	// execute against phase objects which are a match for the provided selector type. For instance, a probe using a GroupKind selector
	// for ConfigMaps will automatically be considered to have passed for any non-ConfigMap object, but will halt any phase containing
	// a ConfigMap if that particular object does not pass the probe check.
	//
	// The maximum number of probes is 20.
	//
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +listType=atomic
	// +optional
	// <opcon:experimental>
	ProgressionProbes []ProgressionProbe `json:"progressionProbes,omitempty"`

	// collisionProtection is a required field that specifies the default collision protection
	// strategy for all objects in this content. Individual phases or objects can override this value.
	//
	// This value is used as the default for any phase or object that does not explicitly specify
	// its own collisionProtection. The resolution order is: object > phase > content.
	//
	// +required
	CollisionProtection CollisionProtection `json:"collisionProtection,omitempty"`
}

// ProgressionProbe provides a custom probe definition, consisting of an object selection method and assertions.
type ProgressionProbe struct {
	// selector is a required field which defines the method by which we select objects to apply the below
	// assertions to. Any object which matches the defined selector will have all the associated assertions
	// applied against it.
	//
	// If no objects within a phase are selected by the provided selector, then all assertions defined here
	// are considered to have succeeded.
	//
	// +required
	// <opcon:experimental>
	Selector ObjectSelector `json:"selector,omitzero"`

	// assertions is a required list of checks which will run against the objects selected by the selector. If
	// one or more assertions fail then the phase within which the object lives will not be considered
	// 'Ready', blocking rollout of all subsequent phases.
	//
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +listType=atomic
	// +required
	// <opcon:experimental>
	Assertions []Assertion `json:"assertions,omitempty"`
}

// ObjectSelector is a discriminated union which defines the method by which we select objects to make assertions against.
// +union
// +kubebuilder:validation:XValidation:rule="self.type == 'GroupKind' ?has(self.groupKind) : !has(self.groupKind)",message="groupKind is required when type is GroupKind, and forbidden otherwise"
// +kubebuilder:validation:XValidation:rule="self.type == 'Label' ?has(self.label) : !has(self.label)",message="label is required when type is Label, and forbidden otherwise"
type ObjectSelector struct {
	// type is a required field which specifies the type of selector to use.
	//
	// The allowed selector types are "GroupKind" and "Label".
	//
	// When set to "GroupKind", all objects which match the specified group and kind will be selected.
	// When set to "Label", all objects which match the specified labels and/or expressions will be selected.
	//
	// +unionDiscriminator
	// +kubebuilder:validation:Enum=GroupKind;Label
	// +required
	// <opcon:experimental>
	Type SelectorType `json:"type,omitempty"`

	// groupKind specifies the group and kind of objects to select. Note that this selector
	// has a limitation in that it does not discriminate based on the version of the object;
	// until this gap is closed users of this selector should take into account the possibility
	// of different versions of the same groupKind not being able to pass assertions in the
	// same way.
	//
	// Required when type is "GroupKind".
	//
	// Uses the Kubernetes format specified here:
	// https://pkg.go.dev/k8s.io/apimachinery/pkg/apis/meta/v1#GroupKind
	//
	// +optional
	// +unionMember
	// <opcon:experimental>
	GroupKind metav1.GroupKind `json:"groupKind,omitempty,omitzero"`

	// label is the label selector definition.
	//
	// Required when type is "Label".
	//
	// A probe using a Label selector will be executed against every object matching the labels or expressions; you must use care
	// when using this type of selector. For example, if multiple Kind objects are selected via labels then the probe is
	// likely to fail because the values of different Kind objects rarely share the same schema.
	//
	// The LabelSelector field uses the following Kubernetes format:
	// https://pkg.go.dev/k8s.io/apimachinery/pkg/apis/meta/v1#LabelSelector
	// Requires exactly one of matchLabels or matchExpressions.
	//
	// +optional
	// +unionMember
	// +kubebuilder:validation:XValidation:rule="(has(self.matchExpressions) && !has(self.matchLabels)) || (!has(self.matchExpressions) && has(self.matchLabels))",message="exactly one of matchLabels or matchExpressions must be set"
	// <opcon:experimental>
	Label metav1.LabelSelector `json:"label,omitempty,omitzero"`
}

// SelectorType defines the type of selector used for progressionProbes.
// +enum
type SelectorType string

const (
	SelectorTypeGroupKind SelectorType = "GroupKind"
	SelectorTypeLabel     SelectorType = "Label"
)

// ProbeType defines the type of probe used as an assertion.
// +enum
type ProbeType string

const (
	ProbeTypeConditionEqual ProbeType = "ConditionEqual"
	ProbeTypeCEL            ProbeType = "CEL"
	ProbeTypeFieldsEqual    ProbeType = "FieldsEqual"
	ProbeTypeFieldValue     ProbeType = "FieldValue"
)

// Assertion is a discriminated union which defines the probe type and definition used as an assertion.
// +union
// +kubebuilder:validation:XValidation:rule="self.type == 'ConditionEqual' ?has(self.conditionEqual) : !has(self.conditionEqual)",message="conditionEqual is required when type is ConditionEqual, and forbidden otherwise"
// +kubebuilder:validation:XValidation:rule="self.type == 'CEL' ?has(self.cel) : !has(self.cel)",message="cel is required when type is CEL, and forbidden otherwise"
// +kubebuilder:validation:XValidation:rule="self.type == 'FieldsEqual' ?has(self.fieldsEqual) : !has(self.fieldsEqual)",message="fieldsEqual is required when type is FieldsEqual, and forbidden otherwise"
// +kubebuilder:validation:XValidation:rule="self.type == 'FieldValue' ?has(self.fieldValue) : !has(self.fieldValue)",message="fieldValue is required when type is FieldValue, and forbidden otherwise"
type Assertion struct {
	// type is a required field which specifies the type of probe to use.
	//
	// The allowed probe types are "ConditionEqual", "CEL", "FieldsEqual", and "FieldValue".
	//
	// When set to "ConditionEqual", the probe checks objects that have reached a condition of specified type and status.
	// When set to "CEL", the probe evaluates a boolean CEL rule against the object.
	// When set to "FieldsEqual", the probe checks that the values found at two provided field paths are matching.
	// When set to "FieldValue", the probe checks that the value found at the provided field path matches what was specified.
	//
	// +unionDiscriminator
	// +kubebuilder:validation:Enum=ConditionEqual;CEL;FieldsEqual;FieldValue
	// +required
	// <opcon:experimental>
	Type ProbeType `json:"type,omitempty"`

	// conditionEqual contains the expected condition type and status.
	//
	// +unionMember
	// +optional
	// <opcon:experimental>
	ConditionEqual ConditionEqualProbe `json:"conditionEqual,omitzero"`

	// cel contains a boolean CEL rule evaluated against the object's live state.
	// A False result reports the configured message; an evaluation error produces
	// Unknown and reports the error instead. Compilation and boolean result-type
	// checking occur before evaluation, not during CR admission.
	// Required when type is "CEL", and forbidden otherwise.
	// +unionMember
	// +optional
	CEL ProbeCELSpec `json:"cel,omitzero"`

	// fieldsEqual contains the two field paths whose values are expected to match.
	//
	// +unionMember
	// +optional
	// <opcon:experimental>
	FieldsEqual FieldsEqualProbe `json:"fieldsEqual,omitzero"`

	// fieldValue contains the expected field path and value found within.
	//
	// +unionMember
	// +optional
	// <opcon:experimental>
	FieldValue FieldValueProbe `json:"fieldValue,omitzero"`
}

// ProbeCELSpec uses Common Expression Language (CEL) to probe an object.
// CEL rules must evaluate to a boolean to be valid. The variable self refers to
// the live Kubernetes resource described by the enclosing phase-object entry,
// including its status.
// See:
// https://kubernetes.io/docs/reference/using-api/cel
// https://github.com/google/cel-go
type ProbeCELSpec struct {
	// rule is the CEL expression to evaluate. The dynamically typed variable self
	// refers to the live Kubernetes resource described by the enclosing phase-object
	// entry, including its status, regardless of the desired manifest's source.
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
	// <opcon:experimental>
	Type string `json:"type,omitempty"`

	// status sets the expected condition status.
	//
	// Allowed values are "True" and "False".
	//
	// +kubebuilder:validation:Enum=True;False
	// +required
	// <opcon:experimental>
	Status string `json:"status,omitempty"`
}

// FieldsEqualProbe defines the paths of the two fields required to match for the probe to succeed.
type FieldsEqualProbe struct {
	// fieldA sets the field path for the first field, i.e. "spec.replicas". The probe will fail
	// if the path does not exist.
	//
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=200
	// +kubebuilder:validation:XValidation:rule="self.matches('^[a-zA-Z0-9]+(?:\\\\.[a-zA-Z0-9]+)*$')",message="must contain a valid field path. valid fields contain upper or lower-case alphanumeric characters separated by the \".\" character."
	// +required
	// <opcon:experimental>
	FieldA string `json:"fieldA,omitempty"`

	// fieldB sets the field path for the second field, i.e. "status.readyReplicas". The probe will fail
	// if the path does not exist.
	//
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=200
	// +kubebuilder:validation:XValidation:rule="self.matches('^[a-zA-Z0-9]+(?:\\\\.[a-zA-Z0-9]+)*$')",message="must contain a valid field path. valid fields contain upper or lower-case alphanumeric characters separated by the \".\" character."
	// +required
	// <opcon:experimental>
	FieldB string `json:"fieldB,omitempty"`
}

// FieldValueProbe defines the path and value expected within for the probe to succeed.
type FieldValueProbe struct {
	// fieldPath sets the field path for the field to check, i.e. "status.phase". The probe will fail
	// if the path does not exist.
	//
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=200
	// +kubebuilder:validation:XValidation:rule="self.matches('^[a-zA-Z0-9]+(?:\\\\.[a-zA-Z0-9]+)*$')",message="must contain a valid field path. valid fields contain upper or lower-case alphanumeric characters separated by the \".\" character."
	// +required
	// <opcon:experimental>
	FieldPath string `json:"fieldPath,omitempty"`

	// value sets the expected value found at fieldPath, i.e. "Bound".
	//
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=200
	// +required
	// <opcon:experimental>
	Value string `json:"value,omitempty"`
}

// ClusterObjectSetLifecycleState specifies the lifecycle state of the ClusterObjectSet.
// +kubebuilder:validation:Enum=Active;Archived
type ClusterObjectSetLifecycleState string

const (
	// ClusterObjectSetLifecycleStateActive / "Active" is the default lifecycle state.
	ClusterObjectSetLifecycleStateActive ClusterObjectSetLifecycleState = "Active"
	// ClusterObjectSetLifecycleStateArchived / "Archived" archives the revision for historical or auditing purposes.
	// The revision is removed from the owner list of all other objects previously under management and all objects
	// that did not transition to a succeeding revision are deleted.
	ClusterObjectSetLifecycleStateArchived ClusterObjectSetLifecycleState = "Archived"
)

// ClusterObjectSetPhase represents a group of objects that are applied together. The phase is considered
// complete only after all objects pass their status probes.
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
// +kubebuilder:validation:Enum=InlineManifest;SecretReference
type ObjectType string

const (
	ObjectTypeInlineManifest  ObjectType = "InlineManifest"
	ObjectTypeSecretReference ObjectType = "SecretReference"
)

// ClusterObjectSetObject represents a Kubernetes object to be applied as part
// of a phase, along with its collision protection settings.
//
// Exactly one of inlineManifest or secretRef must be set.
//
// +union
// +kubebuilder:validation:XValidation:rule="self.type == 'InlineManifest' ?has(self.inlineManifest) : !has(self.inlineManifest)",message="inlineManifest is required when type is InlineManifest, and forbidden otherwise"
// +kubebuilder:validation:XValidation:rule="self.type == 'SecretReference' ?has(self.secretRef) : !has(self.secretRef)",message="secretRef is required when type is SecretReference, and forbidden otherwise"
type ClusterObjectSetObject struct {
	// type is a required field which specifies the type of object to use.
	//
	// The allowed object types are "InlineManifest" and "SecretReference".
	//
	// When set to "InlineManifest", object manifests are supplied inline, as valid Kubernetes resources with apiVersion, kind, and metadata fields.
	// When set to "SecretReference", objects are supplied as references to a Secret that holds the serialized object manifest.
	//
	// +unionDiscriminator
	// +required
	// <opcon:experimental>
	Type ObjectType `json:"type,omitempty"`

	// inlineManifest is an optional embedded Kubernetes object to be applied.
	//
	// Exactly one of inlineManifest or secretRef must be set.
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

	// secretRef is an optional reference to a Secret that holds the serialized
	// object manifest.
	//
	// Exactly one of inlineManifest or secretRef must be set.
	//
	// +unionMember
	// +optional
	SecretRef SecretSourceRef `json:"secretRef,omitzero"`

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

// SecretSourceRef references content within a Secret that contains a
// serialized object manifest.
type SecretSourceRef struct {
	// name is the name of the referenced Secret.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:XValidation:rule=`!format.dns1123Subdomain().validate(self).hasValue()`,message="the value must consist of only lowercase alphanumeric characters, hyphens, and dots, and must start and end with an alphanumeric character."
	Name string `json:"name,omitempty"`

	// namespace is the namespace of the referenced Secret.
	// When empty, defaults to the OLM system namespace during ref resolution.
	//
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:XValidation:rule=`!format.dns1123Label().validate(self).hasValue()`,message="the value must consist of only lowercase alphanumeric characters and hyphens, and must start and end with an alphanumeric character."
	Namespace string `json:"namespace,omitempty"`

	// key is the data key within the referenced Secret containing the
	// object manifest content. The value at this key must be a
	// JSON-serialized Kubernetes object manifest.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:XValidation:rule=`self.matches('^[-._a-zA-Z0-9]+$')`,message="must consist only of alphanumeric characters, '-', '_', or '.'"
	Key string `json:"key,omitempty"`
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
type ClusterObjectSetStatus struct {
	// conditions is an optional list of status conditions describing the state of the
	// ClusterObjectSet.
	//
	// The Ready condition represents the state of the revision.
	// True means all objects are at the desired state; False means one or more
	// objects are not at the desired state; Unknown is the initial state, before
	// the first reconciliation has evaluated the revision.
	//   - Unknown with reason Pending: the revision has not yet been evaluated (initial state, set when the condition is first created).
	//   - True with reason AllObjectsReady: the revision has rolled out and all objects are at the desired state.
	//   - False with reason ObjectsNotReady: one or more objects are still being applied or have not yet passed their readiness probes during rollout.
	//   - False with reason Superseded: one or more objects have been adopted by a newer revision of the object set.
	//   - False with reason ObjectCollision: one or more objects are controlled by another owner, or are unowned while collision protection prevents adoption, so this revision cannot take ownership of them.
	//   - False with reason PreconditionsNotMet: a precondition for applying the revision is not yet satisfied (a referenced Secret is mutable or has invalid or changed content, a revision-wide preflight check was rejected, or a phase's preflight dry-run was rejected because RBAC or dependency CRDs have not yet propagated or a dependency such as the target namespace does not exist yet); the revision keeps retrying and recovers once the precondition is met.
	//   - False with reason InvalidSpecification: the revision spec is invalid (a malformed revision/phase object or progression probe, or a phase's preflight dry-run was rejected permanently, e.g. a schema violation or an immutable field) and requires a spec change to proceed.
	//   - False with reason Archiving: the revision is being archived and its owned objects are still being torn down.
	//   - False with reason Archived: the revision has been archived and its objects have been torn down.
	//
	// Rollout completion is recorded separately by status.completedAt.
	//
	// +listType=map
	// +listMapKey=type
	// +optional
	// +patchStrategy=merge
	// +patchMergeKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"` //nolint:kubeapilinter // This CRD uses structural list-map validation, not protobuf serialization.

	// objectCounts reports aggregate object counts across all phases.
	// Values are sums across all observed phases.
	// It is omitted until counts have been computed; when present, all count
	// fields are reported (including zeros).
	// +optional
	ObjectCounts ObjectCounts `json:"objectCounts,omitzero"`

	// observedPhases records the content hashes of resolved phases
	// at first successful reconciliation. This is used to detect if
	// referenced object sources were deleted and recreated with
	// different content. Each entry covers all fully-resolved object
	// manifests within a phase, making it source-agnostic.
	//
	// +kubebuilder:validation:MaxItems=20
	// +listType=map
	// +listMapKey=name
	// +optional
	ObservedPhases []ObservedPhase `json:"observedPhases,omitempty"`

	// completedAt is the timestamp at which the revision was first observed to be
	// ready, meaning it had successfully rolled out and all of its objects passed
	// their probes. It is set once and is immutable thereafter.
	//
	// +kubebuilder:validation:XValidation:rule="self == oldSelf || oldSelf == null",message="completedAt is immutable, once set"
	// +optional
	CompletedAt metav1.Time `json:"completedAt,omitempty,omitzero"`
}

// ObservedPhase reports a phase's current lifecycle state and sparse
// diagnostics together with its pinned content digest and historical
// completion.
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.completedAt) || has(self.completedAt)",message="completedAt cannot be removed once set"
type ObservedPhase struct {
	// name is the phase name matching a phase in spec.phases.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:XValidation:rule=`!format.dns1123Label().validate(self).hasValue()`,message="the value must consist of only lowercase alphanumeric characters and hyphens, and must start and end with an alphanumeric character."
	Name string `json:"name,omitempty"`

	// status summarizes the current lifecycle state of this phase:
	//   - Unknown: no usable evaluation of the phase exists yet.
	//   - Pending: application is waiting for an earlier phase, or teardown is
	//     waiting for a later phase.
	//   - Stabilizing: all objects are synced to this ClusterObjectSet, but at least one
	//     progression-probe result is false or unknown.
	//   - Ready: all objects are synced to this ClusterObjectSet and pass their
	//     progression probes, if any are defined.
	//   - PreconditionsNotMet: a precondition for applying the phase is not yet
	//     satisfied, for example a rejected preflight dry-run; the ClusterObjectSet
	//     keeps retrying and recovers once the precondition is met.
	//   - InvalidSpecification: the phase's declared content is malformed;
	//     correcting the configuration requires creating a replacement
	//     ClusterObjectSet.
	//   - ObjectCollision: one or more objects are controlled by another
	//     owner, or are unowned while collision protection prevents adoption,
	//     so this ClusterObjectSet cannot take ownership of them.
	//   - Superseded: at least one object is controlled by another
	//     ClusterObjectSet in the same group with a higher .spec.revision.
	//   - Archiving: this is the active teardown phase and owned objects remain to be removed.
	//   - Archived: this ClusterObjectSet's teardown responsibility for the phase is complete;
	//     objects adopted by newer ClusterObjectSets may still exist.
	//
	// Superseded does not imply that progression probes pass. Failing or unknown
	// probes may still prevent later phases from advancing.
	// PreconditionsNotMet, InvalidSpecification, and ObjectCollision statuses
	// do not imply a terminal failure or a fixed retry policy.
	// +required
	Status PhaseStatus `json:"status,omitempty"`

	// completedAt is the timestamp when this phase was first observed Ready.
	// Omitted until that observation. Once recorded, it cannot change or be
	// removed, even if the phase later fails its progression probes or is
	// superseded.
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf || oldSelf == null",message="completedAt is immutable, once set"
	CompletedAt metav1.Time `json:"completedAt,omitempty,omitzero"`

	// message provides human-readable context, such as a phase-wide validation
	// failure or the reason a phase is waiting. Consumers must not parse this
	// message. At most 1024 characters; longer messages are truncated by the
	// controller.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Message string `json:"message,omitempty"`

	// digest is the digest of the phase's resolved object content
	// at first successful resolution, in the format "<algorithm>:<hex>".
	// Currently, sha256 is the only supported algorithm.
	//
	// +required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf || oldSelf.size() == 0",message="digest is immutable"
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:XValidation:rule=`self.matches('^[a-z0-9]+:[a-f0-9]+$')`,message="digest must be in the format '<algorithm>:<hex>'"
	Digest string `json:"digest,omitempty"`

	// lastTransitionTime is the timestamp when the current status was first
	// reported or last changed. Changes to message alone do not update this
	// timestamp.
	// +required
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Format=date-time
	LastTransitionTime metav1.Time `json:"lastTransitionTime,omitempty,omitzero"`

	// objectDetails reports per-object facts for objects with current problems or
	// notable ownership; it is not a full object inventory. An object is listed
	// when it fails preflight validation or has progression probes that are not
	// passing, except in phases waiting for an earlier phase. Objects are also
	// listed when this ClusterObjectSet cannot take ownership of them (even in
	// waiting phases), when a newer ClusterObjectSet has adopted them, or when
	// they await deletion in the active teardown phase. Entries are removed when
	// those facts no longer apply.
	// At most 50 entries, matching the maximum number of objects per phase.
	// +kubebuilder:validation:MaxItems=50
	// +listType=atomic
	// +optional
	ObjectDetails []ObjectStatus `json:"objectDetails,omitempty"`
}

// ObjectCounts reports the number of objects in a ClusterObjectSet by state.
type ObjectCounts struct {
	// total is the number of objects in this object set.
	// +required
	// +kubebuilder:validation:Minimum:=0
	// +kubebuilder:validation:Maximum:=1000
	Total *int64 `json:"total,omitempty"`

	// present is the number of objects in this object set that exist on the
	// cluster and are owned by this object set, or another in the same group.
	// During reconcile, this counts objects that the controller has found or
	// created. During teardown, this decrements toward zero as objects are deleted.
	// +required
	// +kubebuilder:validation:Minimum:=0
	// +kubebuilder:validation:Maximum:=1000
	Present *int64 `json:"present,omitempty"`

	// synced is the number of objects in this object set whose cluster state
	// matches the desired state. Set to zero during teardown.
	// +required
	// +kubebuilder:validation:Minimum:=0
	// +kubebuilder:validation:Maximum:=1000
	Synced *int64 `json:"synced,omitempty"`

	// ready is the number of objects in this object set that are synced
	// and pass their assertions.
	// +required
	// +kubebuilder:validation:Minimum:=0
	// +kubebuilder:validation:Maximum:=1000
	Ready *int64 `json:"ready,omitempty"`
}

// ObjectStatus reports observed facts about an object with current problems or
// notable ownership. The object may be missing or controlled by a conflicting
// owner; it is not necessarily managed by this ClusterObjectSet. At least one of
// probeResults, ownership, deletion, or validationErrors is set.
// +kubebuilder:validation:XValidation:rule="has(self.probeResults) || has(self.ownership) || has(self.deletion) || has(self.validationErrors)",message="at least one of probeResults, ownership, deletion, or validationErrors must be set"
type ObjectStatus struct {
	// object identifies the object by apiVersion, kind, namespace, and name,
	// matching the declared object manifest.
	// +required
	Object ObjectReference `json:"object,omitzero"`

	// probeResults lists the object's progression probe results that are not passing,
	// keyed by probe type. Probes of objects in phases that are waiting for an
	// earlier phase are not reported. At most 8 entries.
	// +kubebuilder:validation:MaxItems=8
	// +listType=map
	// +listMapKey=type
	// +optional
	ProbeResults []ObjectProbeResult `json:"probeResults,omitempty"`

	// ownership reports when this ClusterObjectSet does not control the object:
	//   - Colliding: the object exists but this ClusterObjectSet cannot take
	//     ownership of it under the configured collision protection policy.
	//   - Superseded: the object is controlled by another ClusterObjectSet in the
	//     same group with a higher .spec.revision.
	//
	// Omitted when this ClusterObjectSet controls the object.
	// +optional
	Ownership ObjectOwnership `json:"ownership,omitempty"`

	// deletion reports the object's teardown state:
	//   - AwaitingDeletion: the object is owned by this ClusterObjectSet, has been
	//     requested for deletion, and is not yet gone from the cluster.
	//
	// Omitted when the object is not being torn down.
	// +optional
	Deletion ObjectDeletion `json:"deletion,omitempty"`

	// validationErrors contains human-readable explanations of why the object
	// failed preflight validation. Consumers must not parse these messages.
	// Omitted when the object has no reportable preflight errors, including
	// when the phase is waiting for an earlier phase.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=18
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

// ObjectProbeResult reports a progression probe result that is not passing.
type ObjectProbeResult struct {
	// type is the probe type, for example "Progress", the aggregate of the
	// ClusterObjectSet's progression probes that apply to the object.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Type string `json:"type,omitempty"`

	// status is the probe result:
	//   - False: the probe evaluated to false.
	//   - Unknown: the probe result could not be determined, for example because
	//     the object's status has not yet been reported or is outdated.
	// +required
	Status ObjectProbeResultStatus `json:"status,omitempty"`

	// messages provides bounded human-readable explanations of the result.
	// Consumers must not parse these messages. Messages describe an aggregate
	// result; their number is not the number of failed assertions.
	// +kubebuilder:validation:MaxItems=18
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=1024
	// +listType=atomic
	// +optional
	Messages []string `json:"messages,omitempty"`
}

// ObjectProbeResultStatus is the status of a progression probe result that is not passing.
// +kubebuilder:validation:Enum=False;Unknown
type ObjectProbeResultStatus string

const (
	// ObjectProbeResultStatusFalse indicates the probe evaluated to false.
	ObjectProbeResultStatusFalse ObjectProbeResultStatus = "False"
	// ObjectProbeResultStatusUnknown indicates the probe result could not be determined.
	ObjectProbeResultStatusUnknown ObjectProbeResultStatus = "Unknown"
)

// ObjectOwnership describes why a ClusterObjectSet does not control an object.
// +kubebuilder:validation:Enum=Colliding;Superseded
type ObjectOwnership string

const (
	// ObjectOwnershipColliding indicates the object exists but the ClusterObjectSet
	// cannot take ownership of it under the configured collision protection policy.
	ObjectOwnershipColliding ObjectOwnership = "Colliding"
	// ObjectOwnershipSuperseded indicates the object is controlled by another
	// ClusterObjectSet in the same group with a higher .spec.revision.
	ObjectOwnershipSuperseded ObjectOwnership = "Superseded"
)

// ObjectDeletion describes an object's teardown state.
// +kubebuilder:validation:Enum=AwaitingDeletion
type ObjectDeletion string

const (
	// ObjectDeletionAwaitingDeletion indicates the object is owned by the
	// ClusterObjectSet, has been requested for deletion, and is not yet gone.
	ObjectDeletionAwaitingDeletion ObjectDeletion = "AwaitingDeletion"
)

// PhaseStatus describes the current state of a phase in the rollout.
//
// +kubebuilder:validation:Enum=Unknown;Pending;Stabilizing;Ready;PreconditionsNotMet;InvalidSpecification;ObjectCollision;Superseded;Archiving;Archived
type PhaseStatus string

const (
	// PhaseStatusObjectCollision indicates one or more objects are controlled
	// by another owner, or are unowned while collision protection prevents
	// adoption, so this ClusterObjectSet cannot take ownership of them.
	PhaseStatusObjectCollision PhaseStatus = "ObjectCollision"

	// PhaseStatusPending indicates writes are waiting for an earlier application
	// phase or a later teardown phase.
	PhaseStatusPending PhaseStatus = "Pending"

	// PhaseStatusStabilizing indicates all objects in this phase are synced to
	// this ClusterObjectSet, but at least one progression-probe result is false or unknown.
	PhaseStatusStabilizing PhaseStatus = "Stabilizing"

	// PhaseStatusReady indicates all objects in this phase are synced to this
	// ClusterObjectSet and pass their progression probes, if any are defined.
	PhaseStatusReady PhaseStatus = "Ready"

	// PhaseStatusPreconditionsNotMet indicates a precondition for applying the
	// phase is not yet satisfied; the ClusterObjectSet keeps retrying and
	// recovers once the precondition is met.
	PhaseStatusPreconditionsNotMet PhaseStatus = "PreconditionsNotMet"

	// PhaseStatusInvalidSpecification indicates the phase's declared content is
	// malformed; correcting the configuration requires creating a replacement
	// ClusterObjectSet.
	PhaseStatusInvalidSpecification PhaseStatus = "InvalidSpecification"

	// PhaseStatusUnknown indicates no usable evaluation of this phase exists yet.
	PhaseStatusUnknown PhaseStatus = "Unknown"

	// PhaseStatusSuperseded indicates at least one object in this phase has been
	// adopted by a newer ClusterObjectSet in the same group. Failing or unknown
	// progression probes may still prevent later phases from advancing and remain
	// visible in objectDetails.
	PhaseStatusSuperseded PhaseStatus = "Superseded"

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
// +kubebuilder:printcolumn:name="#Total",type=integer,JSONPath=`.status.objectCounts.total`
// +kubebuilder:printcolumn:name="#Present",type=integer,JSONPath=`.status.objectCounts.present`
// +kubebuilder:printcolumn:name="#Synced",type=integer,JSONPath=`.status.objectCounts.synced`
// +kubebuilder:printcolumn:name="#Ready",type=integer,JSONPath=`.status.objectCounts.ready`
// +kubebuilder:printcolumn:name=Age,type=date,JSONPath=`.metadata.creationTimestamp`

// ClusterObjectSet represents an immutable snapshot of Kubernetes objects to
// apply and manage on the cluster. Each revision contains objects organized into
// phases that roll out sequentially. The same object can only be managed by a
// single revision at a time. Ownership of objects is transitioned from one revision
// to the next as new revisions are rolled out. A ClusterObjectDeployment requests
// archival of its older active revisions after observing a completed, active
// revision it owns. Standalone ClusterObjectSet producers must explicitly set
// spec.lifecycleState to "Archived" on the older revisions they manage after a
// successor completes.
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
