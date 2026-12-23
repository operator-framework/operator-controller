#!/usr/bin/env bash

set -e

# This uses a custom CRD generator to create "standard" and "experimental" CRDs

# The names of the generated CRDs
CE="olm.operatorframework.io_clusterextensions.yaml"
CC="olm.operatorframework.io_clustercatalogs.yaml"
CR="olm.operatorframework.io_clusterobjectsets.yaml"
COD="olm.operatorframework.io_clusterobjectdeployments.yaml"
COA="olm.operatorframework.io_clusterobjectarchives.yaml"

# order for modules and crds must match
# each item in crds must be unique, and should be associated with a module
modules=("operator-controller" "catalogd" "object-controller" "object-controller" "object-controller")
crds=("${CE}" "${CC}" "${CR}" "${COD}" "${COA}")

# Channels must much those in the generator
channels=("standard" "experimental")

# Create the temp output directories
CRD_TMP=$(mktemp -d)
# Clean up the temp output directories
trap "rm -rf ${CRD_TMP}" EXIT

for c in ${channels[@]}; do
    mkdir -p ${CRD_TMP}/${c}
done

# This calculates the controller-tools version, to keep the annotation correct
CONTROLLER_TOOLS_VER=$(go list -m sigs.k8s.io/controller-tools | awk '{print $2}')

# Generate the CRDs
go run ./hack/tools/crd-generator ${CRD_TMP} ${CONTROLLER_TOOLS_VER}

# Copy the generated files
for b in ${!modules[@]}; do
    for c in ${channels[@]}; do
        # CRDs for kinds not listed in the standardKinds map in crd-generator/main.go
        # will not be generated for the standard channel - so we check the expected generated
        # file exists before copying it.
        FILE="${CRD_TMP}/${c}/${crds[${b}]}"
        DST="helm/olmv1/base/${modules[${b}]}/crd/${c}"
        if [ -e "${FILE}" ]; then
            echo "$(date '+%Y/%m/%d %T') ${FILE} --> ${DST}"
            mkdir -p "${DST}"
            cp "${FILE}" "${DST}"
        fi
    done
done
