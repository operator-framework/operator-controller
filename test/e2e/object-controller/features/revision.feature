@ObjectController @ClusterObjectSet
Feature: Install ClusterObjectSet

  As an OLM user I would like to install a ClusterObjectSet directly, without using the cluster extension API.

  Background:
    Given object-controller is available

  Scenario: Probe failure for PersistentVolumeClaim halts phase progression
    Given ServiceAccount "pvc-probe-sa" with needed permissions is available in test namespace
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        progressionProbes:
        - selector:
            type: GroupKind
            groupKind:
              group: ""
              kind: PersistentVolumeClaim
          assertions:
          - type: FieldValue
            fieldValue:
              fieldPath: "status.phase"
              value: "Bound"
        phases:
        - name: pvc
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: PersistentVolumeClaim
              metadata:
                name: test-pvc
                namespace: ${TEST_NAMESPACE}
              spec:
                accessModes:
                - ReadWriteOnce
                storageClassName: ""
                volumeName: test-pv
                resources:
                  requests:
                    storage: 1Mi
        - name: configmap
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap
                namespace: ${TEST_NAMESPACE}
              data:
                name: test-configmap
                version: v1.2.0
        revision: 1
      """

    Then resource "persistentvolumeclaim/test-pvc" is installed
    And ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason ObjectsNotReady and Message:
    """
      1 object(s) are not yet ready.
    """
    And resource "configmap/test-configmap" is not installed

  Scenario: Phases progress when PersistentVolumeClaim becomes "Bound"
    Given ServiceAccount "pvc-probe-sa" with needed permissions is available in test namespace
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        progressionProbes:
        - selector:
            type: GroupKind
            groupKind:
              group: ""
              kind: PersistentVolumeClaim
          assertions:
          - type: FieldValue
            fieldValue:
              fieldPath: "status.phase"
              value: "Bound"
        phases:
        - name: pvc
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: PersistentVolumeClaim
              metadata:
                name: test-pvc
                namespace: ${TEST_NAMESPACE}
              spec:
                accessModes:
                - ReadWriteOnce
                storageClassName: ""
                volumeName: test-pv
                resources:
                  requests:
                    storage: 1Mi
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: PersistentVolume
              metadata:
                name: test-pv
              spec:
                accessModes:
                - ReadWriteOnce
                capacity:
                  storage: 1Mi
                claimRef:
                  apiVersion: v1
                  kind: PersistentVolumeClaim
                  name: test-pvc
                  namespace: ${TEST_NAMESPACE}
                persistentVolumeReclaimPolicy: Delete
                storageClassName: ""
                volumeMode: Filesystem
                local:
                  path: /tmp/persistent-volume
                nodeAffinity:
                  required:
                    nodeSelectorTerms:
                    - matchExpressions:
                      - key: kubernetes.io/hostname
                        operator: NotIn
                        values:
                        - a-node-name-that-should-not-exist
        - name: configmap
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap
                namespace: ${TEST_NAMESPACE}
              data:
                name: test-configmap
                version: v1.2.0
        revision: 1
      """

    Then ClusterObjectSet "${COS_NAME}" reports Ready as True with Reason AllObjectsReady
    And resource "persistentvolume/test-pv" is installed
    And resource "persistentvolumeclaim/test-pvc" is installed
    And resource "configmap/test-configmap" is installed

  Scenario: Phases does not progress when user-provided progressionProbes do not pass
    Given ServiceAccount "pvc-probe-sa" with needed permissions is available in test namespace
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        progressionProbes:
        - selector:
            type: Label
            label:
              matchLabels:
                test-label: foo
          assertions:
          - type: FieldValue
            fieldValue:
              fieldPath: data.foo
              value: bar
        phases:
        - name: cm-1
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap-1
                namespace: ${TEST_NAMESPACE}
                labels:
                  test-label: foo
              data:
                foo: foo
        - name: cm-2
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap-2
                namespace: ${TEST_NAMESPACE}
                labels:
                  test-label: bar
              data:
                name: test-configmap
                version: v1.2.0
        revision: 1
      """

    Then resource "configmap/test-configmap-1" is installed
    And ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason ObjectsNotReady and Message:
    """
      1 object(s) are not yet ready.
    """
    And resource "configmap/test-configmap-2" is not installed

  Scenario: Phases progresses when user-provided progressionProbes pass
    Given ServiceAccount "pvc-probe-sa" with needed permissions is available in test namespace
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        progressionProbes:
        - selector:
            type: GroupKind
            groupKind:
              group: ""
              kind: ConfigMap
          assertions:
          - type: FieldValue
            fieldValue:
              fieldPath: data.foo
              value: bar
        - selector:
            type: GroupKind
            groupKind:
              group: ""
              kind: ServiceAccount
          assertions:
          - type: FieldsEqual
            fieldsEqual:
              fieldA: "metadata.labels.foo"
              fieldB: "metadata.labels.bar"
        - selector:
            type: Label
            label:
              matchExpressions:
                - { key: expkey, operator: In, values: [exercise-label-selector-matchexpressions] }
          assertions:
          - type: ConditionEqual
            conditionEqual:
              type: "Ready"
              status: "True"
        phases:
        - name: phase1
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap-1
                namespace: ${TEST_NAMESPACE}
                labels:
                  test-label: foo
              data:
                foo: bar
        - name: phase2
          objects:
          - type: InlineManifest
            inlineManifest: 
              apiVersion: v1
              kind: ServiceAccount
              metadata:
                name: test-serviceaccount
                namespace: ${TEST_NAMESPACE}
                labels:
                  foo: exercise-fieldsEqual-probe
                  bar: exercise-fieldsEqual-probe
        - name: phase3
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: Pod
              metadata:
                name: test-pod
                namespace: ${TEST_NAMESPACE}
                labels:
                  expkey: exercise-label-selector-matchexpressions
              spec:
                containers:
                - command:
                  - "sleep"
                  args:
                  - "1000"
                  image: busybox:1.36
                  imagePullPolicy: IfNotPresent
                  name: busybox
                  securityContext:
                    allowPrivilegeEscalation: false
                    capabilities:
                      drop:
                      - ALL
                    seccompProfile:
                      type: RuntimeDefault
        - name: phase4
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap-3
                namespace: ${TEST_NAMESPACE}
                labels:
                  test-label: bar
              data:
                if-this-configmap-is-installed: all-prior-phase-probes-have-succeeded
                foo: bar
        revision: 1
      """

    Then resource "configmap/test-configmap-1" is installed
    And resource "serviceaccount/test-serviceaccount" is installed
    And resource "pod/test-pod" is installed
    And resource "configmap/test-configmap-3" is installed
    And ClusterObjectSet "${COS_NAME}" reports Ready as True with Reason AllObjectsReady

  Scenario: Phases do not progress when a CEL progressionProbe does not pass
    Given namespace "${TEST_NAMESPACE}" is available
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        progressionProbes:
        - selector:
            type: Label
            label:
              matchLabels:
                test-label: cel
          assertions:
          - type: CEL
            cel:
              rule: has(self.data.ready) && self.data.ready == "true"
              message: ConfigMap is not ready
        phases:
        - name: cm-1
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap-1
                namespace: ${TEST_NAMESPACE}
                labels:
                  test-label: cel
              data:
                ready: "false"
        - name: cm-2
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap-2
                namespace: ${TEST_NAMESPACE}
        revision: 1
      """
    Then resource "configmap/test-configmap-1" is installed
    And ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason ObjectsNotReady and Message:
    """
      1 object(s) are not yet ready.
    """
    And resource "configmap/test-configmap-2" is not installed

  Scenario: Phases progress when a CEL progressionProbe passes
    Given namespace "${TEST_NAMESPACE}" is available
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        progressionProbes:
        - selector:
            type: Label
            label:
              matchLabels:
                test-label: cel
          assertions:
          - type: CEL
            cel:
              rule: has(self.data.ready) && self.data.ready == "true"
              message: ConfigMap is not ready
        phases:
        - name: cm-1
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap-1
                namespace: ${TEST_NAMESPACE}
                labels:
                  test-label: cel
              data:
                ready: "true"
        - name: cm-2
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap-2
                namespace: ${TEST_NAMESPACE}
        revision: 1
      """
    Then resource "configmap/test-configmap-1" is installed
    And resource "configmap/test-configmap-2" is installed
    And ClusterObjectSet "${COS_NAME}" reports Ready as True with Reason AllObjectsReady

  Scenario: ClusterObjectSet reports InvalidSpecification when a CEL progressionProbe rule does not compile
    Given namespace "${TEST_NAMESPACE}" is available
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        progressionProbes:
        - selector:
            type: GroupKind
            groupKind:
              group: ""
              kind: ConfigMap
          assertions:
          - type: CEL
            cel:
              rule: self.data.ready ==
              message: ConfigMap is not ready
        phases:
        - name: cm-1
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap-1
                namespace: ${TEST_NAMESPACE}
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason InvalidSpecification and Message includes:
    """
      The object set spec is invalid: a progression probe has an invalid CEL rule "self.data.ready =="
    """
    And resource "configmap/test-configmap-1" is not installed

  @COSObjectLifecycle
  Scenario: User can install a ClusterObjectSet with objects stored in Secrets
    Given namespace "${TEST_NAMESPACE}" is available
    When resource is applied
      """
      apiVersion: v1
      kind: Secret
      metadata:
        name: ${COS_NAME}-ref-secret
        namespace: ${TEST_NAMESPACE}
      immutable: true
      type: olm.operatorframework.io/object-data
      stringData:
        configmap: |
          {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {
              "name": "test-configmap-ref",
              "namespace": "${TEST_NAMESPACE}"
            },
            "data": {
              "key": "value"
            }
          }
        deployment: |
          {
            "apiVersion": "apps/v1",
            "kind": "Deployment",
            "metadata": {
              "name": "test-httpd",
              "namespace": "${TEST_NAMESPACE}",
              "labels": {
                "app": "test-httpd"
              }
            },
            "spec": {
              "replicas": 1,
              "selector": {
                "matchLabels": {
                  "app": "test-httpd"
                }
              },
              "template": {
                "metadata": {
                  "labels": {
                    "app": "test-httpd"
                  }
                },
                "spec": {
                  "containers": [
                    {
                      "name": "httpd",
                      "image": "busybox:1.36",
                      "imagePullPolicy": "IfNotPresent",
                      "command": ["httpd"],
                      "args": ["-f", "-p", "8080"],
                      "securityContext": {
                        "allowPrivilegeEscalation": false,
                        "capabilities": {
                          "drop": ["ALL"]
                        },
                        "seccompProfile": {
                          "type": "RuntimeDefault"
                        }
                      }
                    }
                  ]
                }
              }
            }
          }
      """
    And ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        phases:
        - name: resources
          objects:
          - type: SecretReference
            secretRef:
              name: ${COS_NAME}-ref-secret
              namespace: ${TEST_NAMESPACE}
              key: configmap
          - type: SecretReference
            secretRef:
              name: ${COS_NAME}-ref-secret
              namespace: ${TEST_NAMESPACE}
              key: deployment
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as True with Reason AllObjectsReady
    And resource "configmap/test-configmap-ref" is installed
    And resource "deployment/test-httpd" is installed
    And ClusterObjectSet "${COS_NAME}" has observed phase "resources" with a non-empty digest

  Scenario: ClusterObjectSet reports PreconditionsNotMet when referenced Secret is mutable
    Given namespace "${TEST_NAMESPACE}" is available
    And resource is applied
      """
      apiVersion: v1
      kind: Secret
      metadata:
        name: ${COS_NAME}-mutable-secret
        namespace: ${TEST_NAMESPACE}
      type: olm.operatorframework.io/object-data
      stringData:
        configmap: |
          {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {
              "name": "test-cm-mutable",
              "namespace": "${TEST_NAMESPACE}"
            },
            "data": {
              "key": "value"
            }
          }
      """
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        phases:
        - name: resources
          objects:
          - type: SecretReference
            secretRef:
              name: ${COS_NAME}-mutable-secret
              namespace: ${TEST_NAMESPACE}
              key: configmap
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason PreconditionsNotMet and Message:
    """
      Referenced Secret(s) must be immutable but are not: ${TEST_NAMESPACE}/${COS_NAME}-mutable-secret. Recreate them with immutable set to true.
    """

  Scenario: ClusterObjectSet reports PreconditionsNotMet when referenced Secret content changes
    Given namespace "${TEST_NAMESPACE}" is available
    When resource is applied
      """
      apiVersion: v1
      kind: Secret
      metadata:
        name: ${COS_NAME}-change-secret
        namespace: ${TEST_NAMESPACE}
      immutable: true
      type: olm.operatorframework.io/object-data
      stringData:
        configmap: |
          {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {
              "name": "test-cm-change",
              "namespace": "${TEST_NAMESPACE}"
            },
            "data": {
              "key": "original-value"
            }
          }
      """
    And ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        phases:
        - name: resources
          objects:
          - type: SecretReference
            secretRef:
              name: ${COS_NAME}-change-secret
              namespace: ${TEST_NAMESPACE}
              key: configmap
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as True with Reason AllObjectsReady
    And ClusterObjectSet "${COS_NAME}" has observed phase "resources" with a non-empty digest
    # Delete the immutable Secret and recreate with different content
    When resource "secret/${COS_NAME}-change-secret" is removed
    And resource is applied
      """
      apiVersion: v1
      kind: Secret
      metadata:
        name: ${COS_NAME}-change-secret
        namespace: ${TEST_NAMESPACE}
      immutable: true
      type: olm.operatorframework.io/object-data
      stringData:
        configmap: |
          {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {
              "name": "test-cm-change",
              "namespace": "${TEST_NAMESPACE}"
            },
            "data": {
              "key": "TAMPERED-value"
            }
          }
      """
    And ClusterObjectSet "${COS_NAME}" reconciliation is triggered
    Then ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason PreconditionsNotMet and Message includes:
    """
      resolved content of 1 phase(s) has changed since first rollout: "resources"
    """
    # Restore original content — COS should recover
    When resource "secret/${COS_NAME}-change-secret" is removed
    And resource is applied
      """
      apiVersion: v1
      kind: Secret
      metadata:
        name: ${COS_NAME}-change-secret
        namespace: ${TEST_NAMESPACE}
      immutable: true
      type: olm.operatorframework.io/object-data
      stringData:
        configmap: |
          {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {
              "name": "test-cm-change",
              "namespace": "${TEST_NAMESPACE}"
            },
            "data": {
              "key": "original-value"
            }
          }
      """
    And ClusterObjectSet "${COS_NAME}" reconciliation is triggered
    Then ClusterObjectSet "${COS_NAME}" reports Ready as True with Reason AllObjectsReady

  Scenario: ClusterObjectSet reports PreconditionsNotMet when a referenced Secret is missing the key
    Given namespace "${TEST_NAMESPACE}" is available
    And resource is applied
      """
      apiVersion: v1
      kind: Secret
      metadata:
        name: ${COS_NAME}-missing-key-secret
        namespace: ${TEST_NAMESPACE}
      immutable: true
      type: olm.operatorframework.io/object-data
      stringData:
        configmap: |
          {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {
              "name": "test-cm-missing-key",
              "namespace": "${TEST_NAMESPACE}"
            },
            "data": {
              "key": "value"
            }
          }
      """
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        phases:
        - name: resources
          objects:
          - type: SecretReference
            secretRef:
              name: ${COS_NAME}-missing-key-secret
              namespace: ${TEST_NAMESPACE}
              key: does-not-exist
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason PreconditionsNotMet and Message:
    """
      Referenced content is invalid: resolving ref in phase "resources": key "does-not-exist" not found in Secret ${TEST_NAMESPACE}/${COS_NAME}-missing-key-secret. Fix the Secret content.
    """

  Scenario: ClusterObjectSet reports PreconditionsNotMet when a referenced Secret does not exist and recovers once it is created
    Given namespace "${TEST_NAMESPACE}" is available
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        phases:
        - name: resources
          objects:
          - type: SecretReference
            secretRef:
              name: ${COS_NAME}-absent-secret
              namespace: ${TEST_NAMESPACE}
              key: configmap
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason PreconditionsNotMet and Message includes:
    """
      Referenced Secret is missing: resolving ref in phase "resources": getting Secret ${TEST_NAMESPACE}/${COS_NAME}-absent-secret
    """
    When resource is applied
      """
      apiVersion: v1
      kind: Secret
      metadata:
        name: ${COS_NAME}-absent-secret
        namespace: ${TEST_NAMESPACE}
      immutable: true
      type: olm.operatorframework.io/object-data
      stringData:
        configmap: |
          {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {
              "name": "test-cm-absent-secret",
              "namespace": "${TEST_NAMESPACE}"
            },
            "data": {
              "key": "value"
            }
          }
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as True with Reason AllObjectsReady
    And resource "configmap/test-cm-absent-secret" is installed

  Scenario: ClusterObjectSet reports PreconditionsNotMet when a referenced Secret has malformed content
    Given namespace "${TEST_NAMESPACE}" is available
    And resource is applied
      """
      apiVersion: v1
      kind: Secret
      metadata:
        name: ${COS_NAME}-malformed-secret
        namespace: ${TEST_NAMESPACE}
      immutable: true
      type: olm.operatorframework.io/object-data
      stringData:
        configmap: "this is not valid json"
      """
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        phases:
        - name: resources
          objects:
          - type: SecretReference
            secretRef:
              name: ${COS_NAME}-malformed-secret
              namespace: ${TEST_NAMESPACE}
              key: configmap
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason PreconditionsNotMet and Message includes:
    """
      Referenced content is invalid: resolving ref in phase "resources": unmarshaling object from key "configmap" in Secret ${TEST_NAMESPACE}/${COS_NAME}-malformed-secret
    """


  Scenario: Report Object Counts for managed workloads
    Given namespace "${TEST_NAMESPACE}" is available
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        group: ${NAME}
        lifecycleState: Active
        collisionProtection: Prevent
        progressionProbes:
        - selector:
            type: GroupKind
            groupKind:
              group: apps
              kind: Deployment
          assertions:
          - type: ConditionEqual
            conditionEqual:
              type: Available
              status: "True"
        phases:
        - name: workload
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: apps/v1
              kind: Deployment
              metadata:
                name: test-deployment
                namespace: ${TEST_NAMESPACE}
              spec:
                replicas: 1
                selector:
                  matchLabels:
                    app: workload
                template:
                  metadata:
                    labels:
                      app: workload
                  spec:
                    containers:
                    - name: workload
                      image: busybox:1.36
                      imagePullPolicy: IfNotPresent
                      command: ["sleep", "1000"]
                      readinessProbe:
                        exec:
                          command: ["true"]
                        initialDelaySeconds: 120
                      securityContext:
                        allowPrivilegeEscalation: false
                        capabilities:
                          drop:
                          - ALL
                        seccompProfile:
                          type: RuntimeDefault
        - name: config
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: test-configmap
                namespace: ${TEST_NAMESPACE}
              data:
                key: value
        revision: 1
      """
    Then resource "deployment/test-deployment" is installed
    And ClusterObjectSet "${COS_NAME}" reports aggregate object counts: total=2, present=1, synced=1, ready=0
    And ClusterObjectSet "${COS_NAME}" reports Ready as True with Reason AllObjectsReady
    And ClusterObjectSet "${COS_NAME}" reports aggregate object counts: total=2, present=2, synced=2, ready=2
