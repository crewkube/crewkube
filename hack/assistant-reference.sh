#!/bin/sh
# Writes the coding assistant API reference from the docs reference pages, so the two never drift.
# Each page becomes a section; links between the pages become anchors, links into the site absolute.
set -eu
out=assistants/crewkube/references/api.md
{
  printf '# CrewKube v0.1 API\n\nGenerated from docs/reference/ by hack/assistant-reference.sh; do not edit.\n'
  for page in agent modelprovider skill conditions http-api telemetry kubectl-plugin; do
    printf '\n'
    sed -E 's/^(#+) /#\1 /' "docs/reference/$page.md" |
      sed -E 's#\]\(agent\.md(\#[a-z-]+)\)#](\1)#g; s#\]\(modelprovider\.md\)#](\#modelprovider)#g;
        s#\]\(skill\.md\)#](\#skill)#g; s#\]\(conditions\.md\)#](\#condition-reasons)#g;
        s#\]\(\.\./([a-z-]+)/index\.md(\#[a-z-]+)?\)#](https://crewkube.com/\1/\2)#g;
        s#\]\(\.\./([a-z-]+)/([a-z-]+)\.md(\#[a-z-]+)?\)#](https://crewkube.com/\1/\2/\3)#g'
  done
} > "$out"
