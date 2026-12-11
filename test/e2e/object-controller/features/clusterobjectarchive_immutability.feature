@ObjectController @ClusterObjectArchive
Feature: ClusterObjectArchive manifest immutability

  Background:
    Given object-controller is available
    And resource is applied
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectArchive
      metadata:
        name: ${NAME}
      spec:
        type: InlineManifests
        manifests:
          - apiVersion: v1
            kind: ConfigMap
            metadata:
              name: example
              labels:
                role: old
            data:
              x: "a"
      """

  Scenario: Replacing inline ConfigMap data with binaryData is denied
    When resource apply fails with error msg containing "ClusterObjectArchive spec is immutable (ValidatingAdmissionPolicy)."
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectArchive
      metadata:
        name: ${NAME}
      spec:
        type: InlineManifests
        manifests:
          - apiVersion: v1
            kind: ConfigMap
            metadata:
              name: example
              labels:
                role: old
            binaryData:
              x: "Yg=="
      """

  Scenario: Replacing inline metadata labels with annotations is denied
    When resource apply fails with error msg containing "ClusterObjectArchive spec is immutable (ValidatingAdmissionPolicy)."
      """
      apiVersion: olm.operatorframework.io/v1
      kind: ClusterObjectArchive
      metadata:
        name: ${NAME}
      spec:
        type: InlineManifests
        manifests:
          - apiVersion: v1
            kind: ConfigMap
            metadata:
              name: example
              annotations:
                role: new
            data:
              x: "a"
      """

  Scenario: Archive metadata remains mutable
    When labels are added to "clusterobjectarchive/${NAME}"
      | key      | value   |
      | reviewed | example |
    Then resource "clusterobjectarchive/${NAME}" matches
      """
      metadata:
        labels:
          reviewed: example
      """
