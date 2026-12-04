@ObjectController @ClusterObjectSet
Feature: ClusterObjectSet static preflight validation

  As an OLM user applying a ClusterObjectSet directly, I want the revision to be
  rejected with an actionable InvalidSpecification condition when its objects fail
  the preflight validation checks, so that malformed revisions surface clearly
  instead of being silently accepted.

  Background:
    Given object-controller is available

  Scenario: ClusterObjectSet reports InvalidSpecification when the same object appears in multiple phases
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
        - name: phase-a
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: dup-cm
                namespace: ${TEST_NAMESPACE}
              data:
                k: v
        - name: phase-b
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: dup-cm
                namespace: ${TEST_NAMESPACE}
              data:
                k: v
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason InvalidSpecification and Message:
    """
      A preflight check rejected phase "phase-a": ConfigMap ${TEST_NAMESPACE}/dup-cm: This object is declared in more than one phase: "phase-a", "phase-b". Declare it in only one phase.
    """

  Scenario: ClusterObjectSet reports InvalidSpecification when an object manifest carries ownerReferences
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
        - name: phase-a
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: meta-cm
                namespace: ${TEST_NAMESPACE}
                ownerReferences:
                - apiVersion: v1
                  kind: ConfigMap
                  name: some-owner
                  uid: "11111111-1111-1111-1111-111111111111"
                  controller: true
              data:
                k: v
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason InvalidSpecification and Message:
    """
      A preflight check rejected phase "phase-a": ConfigMap ${TEST_NAMESPACE}/meta-cm: metadata.ownerReferences: Forbidden: must be empty.
    """
