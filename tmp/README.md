# GA API shape — review copies

These are the complete Go API type definitions for ClusterObjectDeployment,
ClusterObjectSet, ClusterExtension, and ClusterObjectArchive (with their kind-scoped condition
constants), copied from the `refactor/clusterobjectset-status-api` branch.
They are copied here so the proposed GA shape can be reviewed in its entirety
rather than as a diff against the current types.

This directory is for review only and will not be merged. The files are otherwise
unmodified; they rely only on the unchanged `groupversion_info.go` boilerplate.
Channel-specific descriptions are marked with `<opcon:standard:...>` and
`<opcon:experimental:...>` directives; CRD schemas, printer columns, and
validation are generated from the kubebuilder markers shown here.

## Differences from the current upstream/main experimental CRDs

Note: "removed" below means the field is not part of the proposed standard GA
API, or is not relevant under the `BoxcutterRuntime` feature gate — not
necessarily that the capability is gone from the product.

### ClusterObjectDeployment (`clusterobjectdeployment_types.go`)

- `spec.progressDeadlineMinutes` and the `ProgressDeadlineExceeded` reason for
  `Progressing` remain experimental (omitted from standard-channel CRDs).
- `Available` is replaced by `Ready`, which tracks convergence of the latest
  desired rollout. It is `False` with reason `NewRevisionPending` until the
  latest revision records `status.completedAt`, including before that revision
  is created. After completion, it maps that revision's current `Ready`
  condition to `AllObjectsReady`, `ObjectsNotReady`, `Blocked`, or
  `ObjectCollision`. See [readiness during rollout](#readiness-during-rollout).
- `status.conditions` documentation restructured per Progressing reason, without
  controller internals; `NewClusterObjectSetProgressing` now also covers revision
  creation and adoption.
- `spec.template.metadata` documents its reserved labels
  (`olm.operatorframework.io/template-hash`, `app.kubernetes.io/managed-by`) and
  the label/annotation entry limits and validation.

### ClusterObjectSet (`clusterobjectset_types.go`)

- `spec.group` uses DNS-subdomain syntax, allowing dots and leading digits. It
  remains immutable and capped at 52 characters so `<group>-<revision>` fits in
  a Kubernetes label value.
- Object sources: `secretRef` (Secret reference) replaced by `objectArchiveRef`
  (archive name plus the referenced object's target identity — apiVersion, kind,
  name, namespace — within a `ClusterObjectArchive`); the object `type` enum is now
  `InlineManifest`/`ObjectArchiveRef`. A reference must match exactly one
  manifest. No match or multiple matches set the affected phase to `Blocked`;
  its message distinguishes the two cases.
- `ClusterObjectArchive` (started from #3195, reworked here): the spec is a
  discriminated union with a single content type, `InlineManifests`, whose
  `manifests` list stores embedded Kubernetes manifests inline, each carrying
  its own target identity (replacing the encoded-envelope entry design).
- Probes: revision-level `progressionProbes` (selector +
  `ConditionEqual`/`FieldsEqual`/`FieldValue` assertions) replaced by per-object
  `progressionProbes` supporting `ConditionEqual` and `CEL` rules.
- Status counts: remain grouped under `status.objectCounts`, with
  `{total,present,synced,ready,superseded,colliding}`. `ready` counts synced
  objects that pass their progression probes. The separate health counts
  (`healthyObjects`, `unhealthyObjects`) are removed.
- `status.observedPhases` replaced by `status.phases`: pinned `contentDigest`,
  lifecycle `status` (`Pending`, `Complete`, `Stabilizing`, `Blocked`,
  `Archiving`, or `Archived`, with no separate phase-level `reason`), and
  `objectDetails` entries reporting per-object facts: `objectRef` (apiVersion,
  kind, namespace, and name), `probeResults`
  (keyed by `type`, currently only `Progress`, with `False` or `Unknown` status
  and optional messages), `ownership`
  (`Owned`/`Superseded`/`Conflict`), `deletion` (`AwaitingDeletion`), and
  `validationErrors` (human-readable preflight diagnostics); at least one fact
  is set per entry. `managementScope` is `AllObjects` when no object has handed
  off, `RemainingObjects` after a partial handoff, and `NoObjects` when every
  object in a non-empty phase has handed off. It describes apply targets, not
  whether the phase can write now or whether checks still run. In a partial
  handoff, otherwise healthy objects
  this revision still controls are reported as `Owned`; this does not imply a
  transfer is expected. Transferred objects are listed only if they have another
  reportable fact. If details must be limited, failures and pending deletions
  take priority over entries that only report `Owned`.
  `Pending` covers ordinary apply work and waits on earlier apply phases or
  later teardown phases. A phase waiting to apply can still run preflight dry-runs
  and, when they pass, observe objects without changing them. Dry-run and probe
  failures in waiting phases are not reported. `Blocked` covers unmet preconditions,
  invalid declarations (including static preflight failures before any phase runs),
  and ownership conflicts. The next phase can apply only after the current phase
  is `Complete`. Every object still in scope for apply must be controlled by this
  ClusterObjectSet and match its desired manifest. All configured probes must
  pass, including probes for objects handed off to a recognized sibling. Objects
  without probes have no probe requirement. If only probes are still not passing,
  the phase is `Stabilizing`. The revision `Ready`
  condition reports `False / Blocked` for an invalid specification or an unmet
  precondition, and retains the distinct `ObjectCollision` reason.
- `spec.lifecycleState` documentation updated to assign archival responsibility:
  the owning ClusterObjectDeployment decides when to archive older revisions (on
  recorded rollout completion), the ClusterObjectSet controller tears down a
  revision once `lifecycleState` is set to `Archived`, and standalone callers
  archive explicitly.
- New printer columns: `Superseded` and `Colliding` (counts now served from
  `status.objectCounts`).

### ClusterExtension (`clusterextension_types.go`)

- `spec.namespace` is optional at GA: when omitted, operator-controller
  resolves and creates a managed namespace from the bundle's metadata. The API
  allows adding, changing, or removing the namespace field after creation. Any
  supplied value must be a valid DNS label. If the effective namespace changes,
  namespaced bundle resources are redeployed there. After the new rollout
  completes, the controller removes the previous rollout's resources and deletes
  its namespace only if it was managed by the ClusterExtension.
- `spec.config` (inline bundle configuration) and `status.install.bundle.release`
  are part of the standard API.
- `spec.progressDeadlineMinutes` remains experimental and is omitted from the
  standard-channel CRD.
- `Ready` replaces `Available` and reflects the latest desired rollout. It
  mirrors the managing ClusterObjectDeployment's `Ready` condition for that
  rollout, not a `Ready=True` result from an earlier rollout.
- Condition constants are kind-scoped (`ClusterExtensionType*`,
  `ClusterExtensionReason*`) and live in `clusterextension_types.go`;
  `common_types.go` is removed (see #3205).

The only other change is the `controller-gen.kubebuilder.io/version` annotation
(v0.21.0 → v0.23.0), from regenerating with the current toolchain.

## Readiness during rollout

See the `status.conditions` comments in the [ClusterObjectDeployment API](clusterobjectdeployment_types.go)
and [ClusterExtension API](clusterextension_types.go) for the condition definitions.

| Situation | ClusterObjectDeployment and ClusterExtension `Ready` |
| --- | --- |
| Initial install, before the first rollout completes | `False / NewRevisionPending` |
| Healthy upgrade while an older revision is still serving | `False / NewRevisionPending` until the new revision completes; then `True / AllObjectsReady` if it is ready |
| Upgrade blocked before completion | `False / NewRevisionPending`; see `Progressing` for the blocker |
| Latest revision drifts or fails a probe after completion | `False / ObjectsNotReady`; completion remains recorded |
| Latest revision reports `Ready=False / Blocked` after completion | `False / Blocked` |
| Latest revision reports an ownership collision after completion | `False / ObjectCollision` |

`Ready=False` during an upgrade means the latest desired rollout has not
converged. It does not mean the application is unavailable: an older revision
may still serve traffic.

## Reproduce the diff

To reproduce a full diff for a kind:

```console
git diff upstream/main:api/v1/<kind>_types.go tmp/<kind>_types.go
```
