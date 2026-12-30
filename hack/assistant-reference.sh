#!/bin/sh
# Writes the coding assistant API reference from the docs reference pages, so the two never drift.
# Each page becomes a section; links between the pages become anchors, links into the site absolute.
set -eu
out=assistants/crewkube/references/api.md
{
  printf '# CrewKube API (crewkube.com/v1beta1)\n\nGenerated from docs/reference/ by hack/assistant-reference.sh; do not edit.\n'
  for page in agent modelprovider toolprovider statestore skill application agentrun conditions http-api telemetry \
    kubectl-plugin versioning; do
    printf '\n'
    sed -E 's/^(#+) /#\1 /' "docs/reference/$page.md" |
      sed -E 's#\]\(conditions\.md\)#](\#condition-reasons)#g; s#\]\(kubectl-plugin\.md\)#](\#kubectl-crewkube)#g;
        s#\]\([a-z-]+\.md(\#[a-z-]+)\)#](\1)#g; s#\]\(([a-z-]+)\.md\)#](\#\1)#g;
        s#\]\(\.\./([a-z-]+)/index\.md(\#[a-z-]+)?\)#](https://crewkube.com/\1/\2)#g;
        s#\]\(\.\./([a-z-]+)/([a-z-]+)\.md(\#[a-z-]+)?\)#](https://crewkube.com/\1/\2/\3)#g'
  done
} > "$out"
