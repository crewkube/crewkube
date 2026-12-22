# Assistant skill

The **crewkube skill** teaches an AI coding assistant, such as Claude Code or Codex, to install CrewKube and to write ModelProviders, Agents, and Skills that match the v0.1 API. It is a standard Agent Skill: a `SKILL.md` with the workflows and a reference of every field.

## Install it

=== "Claude Code"

    ```sh
    mkdir -p ~/.claude/skills
    curl -sSfL https://crewkube.com/skills/crewkube.tar.gz | tar -xz -C ~/.claude/skills
    ```

    For one project only, unpack it into the project's `.claude/skills` instead.

=== "Codex"

    ```sh
    mkdir -p ~/.codex/skills
    curl -sSfL https://crewkube.com/skills/crewkube.tar.gz | tar -xz -C ~/.codex/skills
    ```

=== "Other assistants"

    Any assistant that reads Agent Skills works. Unpack the archive into its skills folder; it creates the folder `crewkube` with `SKILL.md` and `references/api.md`.

Start a new session, so the assistant finds the skill. It loads the skill by itself when you ask about CrewKube.

## What the skill makes the assistant do

- Check the current `kubectl` context, and show every command that changes the cluster before it runs it.
- Write resources to files, such as `hello.yaml`, so you keep them, and wait for `Ready` after each apply.
- Never ask for, read, or print an API key: you create the Secret yourself with a command it gives you.
- Use only fields that exist in v0.1, and say when something needs a later version.

The assistant runs commands with your permissions. Read what it proposes before you allow it, as you would with any command.

## Use it

Ask for what you need in your own words, for example "connect OpenAI to the namespace shop as a ModelProvider called hosted" or "hello is not ready, find out why". The skill writes the same resources as the [Getting started](../getting-started/index.md) steps and checks them against this reference.
