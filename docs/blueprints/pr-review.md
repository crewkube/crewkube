# Pull request review

!!! info "Runs on v0.1"
    Ready to run: the YAML, the skill, and a review script are in the repository folder `blueprints/pr-review`.

A team wants a first review of every pull request before a person looks at it: obvious bugs, missing tests, risky changes. A step in the CI pipeline sends the diff to an agent and gets typed findings back, which it posts on the pull request, or uses to fail the build.

<figure markdown="span" id="figure-14-1">
  ![Pull request review: a step in the CI pipeline sends the pull request's diff to the pr-review agent, whose review interface answers with a verdict and typed findings; the agent loads the team's review guidelines skill and uses a model in the cluster or a hosted one; the pipeline posts the findings on the pull request and fails the build when changes are requested](../assets/diagrams/blueprint-pr-review.svg)
  <figcaption>Figure 14.1 · The pipeline sends the diff, the agent answers with typed findings</figcaption>
</figure>

## What you build

- An **Agent** with one typed interface: a diff in, a verdict and findings out. The pipeline's ServiceAccount is the only allowed caller.
- A **Skill** with the team's review rules: what to look for and how to rate it. The model loads it when it reviews.
- A **review step** in the pipeline: a short script that sends the diff and acts on the verdict.

## The resources

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Skill
metadata:
  name: review-guidelines
  namespace: pr-review
spec:
  description: How this team reviews a code change, what to look for, and how to rate findings. Load it before reviewing.
  instructions: |
    Review the diff against checklist.md. Rate each finding with severity.md.
    Report only problems in the changed lines, with the file and the line in the new version.
  files:
    checklist.md: |
      - Correctness: wrong conditions, off-by-one, nil or null access, unhandled errors.
      - Security: secrets in code, injection, missing authorization.
      - Tests: new logic without a test, tests that can never fail.
    severity.md: |
      - blocker: breaks production, loses or exposes data, or is a security hole. Verdict request-changes.
      - major: a bug in a realistic case, or missing tests for risky logic. Verdict request-changes.
      - minor: a bug in an edge case. Verdict comment.
      - nit: a small improvement. Verdict comment or approve.
---
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: pr-review
  namespace: pr-review
spec:
  instructions: |
    You review pull requests. Be specific and brief. Never invent files or lines that are not in the diff.
  model:
    provider: model
    name: gpt-4.1-mini
  skills:
    - name: review-guidelines
  interfaces:
    - name: review
      version: v1
      inputSchema:
        type: object
        required: [title, diff]
        properties:
          title: {type: string, maxLength: 300}
          description: {type: string, maxLength: 10000}
          diff: {type: string, maxLength: 200000}
      outputSchema:
        type: object
        required: [verdict, summary, findings]
        properties:
          verdict: {enum: [approve, comment, request-changes]}
          summary: {type: string, maxLength: 1000}
          findings:
            type: array
            maxItems: 20
            items:
              type: object
              required: [file, severity, message]
              properties:
                file: {type: string}
                line: {type: integer, minimum: 1}
                severity: {enum: [blocker, major, minor, nit]}
                message: {type: string, maxLength: 500}
      allowedCallers:
        - serviceAccount: ci
  limits:
    concurrency: 2
    budget:
      maxDuration: 120s
      maxModelCalls: 4
```

The ModelProvider `model` is any [model provider](../concepts/models.md): a hosted model gives better reviews; a small model in the cluster keeps the code inside it.

## What happens

1. A pull request is opened. The review step runs `git diff` against the base branch and calls `POST /v1/interfaces/review/v1` with the title and the diff, as the ServiceAccount `ci`.
2. The gate checks that the caller is the pipeline and that the input matches the schema; a diff over 200 000 characters is refused before any model call.
3. The runner offers the model the review guidelines; the model loads them, reads the diff, and answers.
4. The gate checks the answer against the output schema, so the pipeline always gets this shape:

    ```json
    {
      "verdict": "request-changes",
      "summary": "The change adds a retry loop without a limit.",
      "findings": [
        {"file": "internal/client/retry.go", "line": 42, "severity": "major",
         "message": "The loop retries forever when the server keeps failing; add a maximum."}
      ]
    }
    ```

5. The step prints the findings or posts them as comments, and fails the build on `request-changes`. The audit line records the call, the verdict's status, and that the skill was loaded, never the code.

## Adapt it

- **Your rules:** edit the skill. Changing it rolls out only this agent; the pipeline stays the same.
- **Another model:** change `model`; the contract and the pipeline stay the same.
- **Larger changes:** raise the diff's `maxLength` and the time budget together.

## Concepts used

[Interfaces](../concepts/interfaces.md) · [Skills](../concepts/skills.md) · [Models](../concepts/models.md) · [Security](../concepts/security.md)
