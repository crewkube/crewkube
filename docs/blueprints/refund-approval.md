# Refund approval

<figure markdown="span" id="figure-19-1">
  ![Refund approval: the support desk submits a refund as an asynchronous run; the refunds agent calls the payments service only after a team lead approves the tool call; a rejection becomes the tool's result](../assets/diagrams/blueprint-refund-approval.svg)
  <figcaption>Figure 19.1 · The payments call waits for a team lead's approval</figcaption>
</figure>

--8<-- "blueprints/refund-approval/README.md:usecase"

--8<-- "blueprints/refund-approval/README.md:needs"

--8<-- "blueprints/refund-approval/README.md:files"

--8<-- "blueprints/refund-approval/README.md:run"

[All files in `blueprints/refund-approval`](https://github.com/crewkube/crewkube/tree/main/blueprints/refund-approval)
