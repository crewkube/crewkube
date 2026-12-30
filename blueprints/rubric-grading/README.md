# Rubric grading

<!-- --8<-- [start:usecase] -->
**Use case.** Give students faster, more consistent feedback on essays or open answers: the agent suggests points and feedback per criterion of the course's rubric, and the teacher reviews and decides.

**Shows.**

- A Skill as the rubric, which teachers change without touching the Agent
- Typed output a learning management system can show: a score from 0 to 10, points and feedback per criterion, and `needsTeacher` for essays the agent should not judge alone
- An input guardrail that redacts email addresses and phone numbers

The agent suggests; the teacher grades. Grading that affects a student's progress needs a person to decide.
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/rubric-grading/namespace.yaml) | Namespace `school` |
| [`skill.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/rubric-grading/skill.yaml) | Skill `essay-rubric` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/rubric-grading/agent.yaml) | ServiceAccount `lms`, Agent `grader` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/rubric-grading
kubectl apply -n school -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n school wait agent/grader --for=condition=Ready --timeout=2m

echo '{"assignment":"Should cities ban cars from their centers? Argue for one side.","essay":"Cities should ban cars from their centers. Air in car-free centers such as Oslo is cleaner, and shops there report more visitors. Some say deliveries get harder, but delivery windows in the morning solve that."}' \
  | kubectl crewkube call grader grade/v1 --caller lms -n school -f -
```

```json
{"score":7,"criteria":[{"criterion":"thesis","points":2,"feedback":"Clear claim in the first sentence."},{"criterion":"evidence","points":2,"feedback":"Name the source for the visitor numbers."}],"needsTeacher":false}
```

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=rubric-grading
```

## Adapt it

- Replace `rubric.md` with your course's rubric; keep `maximum` of `score` equal to its total.
- One Skill per course or assignment type; an Agent can list several and the model loads the one that fits.
- Grade a whole class asynchronously with the submission ID as the idempotency key, as in [document-extraction](https://crewkube.com/blueprints/document-extraction/).
- Clean up: `kubectl delete -k blueprints/rubric-grading`.
<!-- --8<-- [end:run] -->
