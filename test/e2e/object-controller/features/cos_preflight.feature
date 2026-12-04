@ObjectController @ClusterObjectSet
Feature: ClusterObjectSet preflight validation

  As an OLM user applying a ClusterObjectSet directly, I want the revision to be
  rejected with an actionable condition when one of its objects would be rejected
  by the API server: PreconditionsNotMet when the problem can resolve without a
  spec change (and the revision recovers automatically once it does), and
  InvalidSpecification when the object itself is invalid.

  Background:
    Given object-controller is available

  Scenario: ClusterObjectSet reports PreconditionsNotMet when an object targets a non-existent namespace
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        lifecycleState: Active
        collisionProtection: Prevent
        group: ${NAME}
        phases:
        - name: resources
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: cm-x
                namespace: ${COS_NAME}-absent
              data:
                k: v
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason PreconditionsNotMet and Message:
    """
      A preflight check rejected phase "resources": ConfigMap ${COS_NAME}-absent/cm-x: namespaces "${COS_NAME}-absent" not found.
    """
    And ClusterObjectSet "${COS_NAME}" reports phase "resources" with status PreconditionsNotMet
    And ClusterObjectSet "${COS_NAME}" reports phase "resources" object v1 ConfigMap ${COS_NAME}-absent/cm-x with validation error:
    """
      namespaces "${COS_NAME}-absent" not found
    """

  Scenario: ClusterObjectSet reports InvalidSpecification when an object has an invalid spec
    Given namespace "${TEST_NAMESPACE}" is available
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        lifecycleState: Active
        collisionProtection: Prevent
        group: ${NAME}
        phases:
        - name: resources
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: Pod
              metadata:
                name: bad-pod
                namespace: ${TEST_NAMESPACE}
              spec:
                containers: []
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason InvalidSpecification and Message:
    """
      A preflight check rejected phase "resources": Pod ${TEST_NAMESPACE}/bad-pod: Pod "bad-pod" is invalid: spec.containers: Required value.
    """
    And ClusterObjectSet "${COS_NAME}" reports phase "resources" with status InvalidSpecification
    And ClusterObjectSet "${COS_NAME}" reports phase "resources" object v1 Pod ${TEST_NAMESPACE}/bad-pod with validation error:
    """
      Pod "bad-pod" is invalid: spec.containers: Required value
    """

  Scenario: A deployment reports a ConfigMap declared in two phases as an invalid revision
    Given namespace "${TEST_NAMESPACE}" is available
    When resource is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectDeployment
      metadata:
        name: ${NAME}
      spec:
        template:
          spec:
            collisionProtection: Prevent
            phases:
            - name: first
              objects:
              - type: InlineManifest
                inlineManifest:
                  apiVersion: v1
                  kind: ConfigMap
                  metadata:
                    name: duplicate
                    namespace: ${TEST_NAMESPACE}
            - name: second
              objects:
              - type: InlineManifest
                inlineManifest:
                  apiVersion: v1
                  kind: ConfigMap
                  metadata:
                    name: duplicate
                    namespace: ${TEST_NAMESPACE}
            - name: unaffected
              objects:
              - type: InlineManifest
                inlineManifest:
                  apiVersion: v1
                  kind: ConfigMap
                  metadata:
                    name: unaffected
                    namespace: ${TEST_NAMESPACE}
      """
    Then ClusterObjectSet "${NAME}-1" reports Ready as False with Reason InvalidSpecification and Message:
    """
      A preflight check rejected phase "first": ConfigMap ${TEST_NAMESPACE}/duplicate: This object is declared in more than one phase: "first", "second". Declare it in only one phase.
    """
    And ClusterObjectSet "${NAME}-1" reports phase "first" with status InvalidSpecification
    And ClusterObjectSet "${NAME}-1" reports phase "second" with status InvalidSpecification
    And ClusterObjectSet "${NAME}-1" reports phase "first" object v1 ConfigMap ${TEST_NAMESPACE}/duplicate with validation error:
    """
      This object is declared in more than one phase: "first", "second". Declare it in only one phase.
    """
    And ClusterObjectSet "${NAME}-1" reports phase "second" object v1 ConfigMap ${TEST_NAMESPACE}/duplicate with validation error:
    """
      This object is declared in more than one phase: "first", "second". Declare it in only one phase.
    """
    And ClusterObjectSet "${NAME}-1" reports phase "unaffected" with status Unknown
    And ClusterObjectDeployment "${NAME}" reports Progressing as False with Reason RevisionInvalidSpecification and Message includes:
    """
      latest revision "${NAME}-1" has an invalid specification; inspect the ClusterObjectSet for details
    """
    And resource "configmap/duplicate" is not found

  Scenario: ClusterObjectSet recovers once a missing target namespace is created
    When ClusterObjectSet is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectSet
      metadata:
        name: ${COS_NAME}
      spec:
        lifecycleState: Active
        collisionProtection: Prevent
        group: ${NAME}
        phases:
        - name: resources
          objects:
          - type: InlineManifest
            inlineManifest:
              apiVersion: v1
              kind: ConfigMap
              metadata:
                name: cm-x
                namespace: ${COS_NAME}-recover
              data:
                k: v
        revision: 1
      """
    Then ClusterObjectSet "${COS_NAME}" reports Ready as False with Reason PreconditionsNotMet and Message:
    """
      A preflight check rejected phase "resources": ConfigMap ${COS_NAME}-recover/cm-x: namespaces "${COS_NAME}-recover" not found.
    """
    And ClusterObjectSet "${COS_NAME}" reports phase "resources" object v1 ConfigMap ${COS_NAME}-recover/cm-x with validation error:
    """
      namespaces "${COS_NAME}-recover" not found
    """
    When resource is applied
      """
      apiVersion: v1
      kind: Namespace
      metadata:
        name: ${COS_NAME}-recover
      """
    And ClusterObjectSet "${COS_NAME}" reconciliation is triggered
    Then ClusterObjectSet "${COS_NAME}" reports Ready as True with Reason AllObjectsReady
    And ClusterObjectSet "${COS_NAME}" reports phase "resources" with status Ready
    And ClusterObjectSet "${COS_NAME}" reports phase "resources" without object validation errors
