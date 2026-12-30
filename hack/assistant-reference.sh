#!/bin/sh
# Writes the coding assistant API reference from the docs reference pages, so the two never drift.
# Each page becomes a section; links between the pages become anchors, links into the site absolute.
set -eu
out=assistants/crewkube/references/api.md
{
  printf '# CrewKube API (crewkube.com/v1beta1)\n\nGenerated from docs/reference/ by hack/assistant-reference.sh; do not edit.\n'
  for page in agent modelprovider skill toolprovider interfacecontract agentpolicy agentprofile agentrun agenttrigger \
    flow agentevaluation application statestore agentmemory agentknowledge errors http-api telemetry \
    kubectl-plugin versioning; do
    printf '\n'
    # Headings one level down, outside code blocks; the generated "All fields" sections are left out to keep
    # the file small: the tables in the pages cover what an assistant writes.
    awk '/^## All fields$/ { exit } /^ *```/ { fence = !fence } !fence && /^#+ / { $0 = "#" $0 } { print }' "docs/reference/$page.md" |
      sed -E 's#\]\(kubectl-plugin\.md\)#](\#kubectl-crewkube)#g;
        s#\]\([a-z-]+\.md(\#[a-z-]+)\)#](\1)#g; s#\]\(([a-z-]+)\.md\)#](\#\1)#g;
        s#\]\(\.\./([a-z-]+)/index\.md(\#[a-z-]+)?\)#](https://crewkube.com/\1/\2)#g;
        s#\]\(\.\./([a-z-]+)/([a-z-]+)\.md(\#[a-z-]+)?\)#](https://crewkube.com/\1/\2/\3)#g'
  done
} > "$out"
