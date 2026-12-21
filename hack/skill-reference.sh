#!/bin/sh
# Writes the crewkube skill's API reference from the docs reference page, so the two never drift.
# Keeps the sections from "## Agent" up to "## API versioning"; links into the site become absolute.
set -eu
src=docs/reference/index.md
out=skills/crewkube/references/api.md
{
  printf '# CrewKube v0.1 API\n\nGenerated from docs/reference/index.md by hack/skill-reference.sh; do not edit.\n\n'
  sed -n '/^## Agent$/,/^## API versioning$/p' "$src" | sed '$d' |
    sed -E 's#\]\(\.\./([a-z-]+)/index\.md(\#[a-z-]+)?\)#](https://crewkube.com/\1/\2)#g; s#\]\(\.\./([a-z-]+)/([a-z-]+)\.md(\#[a-z-]+)?\)#](https://crewkube.com/\1/\2/\3)#g'
} > "$out"
