# kubectl crewkube

```text
kubectl crewkube call <agent> <interface>/<version> --caller <serviceaccount> [-f <file>|-] [-n <namespace>]
kubectl crewkube catalog [--application <name>] [-n <namespace>]
```

`call` creates a 10-minute token for the caller ServiceAccount, port-forwards to a ready Pod of the agent, sends the input from the file or standard input, and prints the output. An error status is printed with its problem details. You need permission to create tokens for the ServiceAccount and to port-forward to Pods.

`catalog` prints one OpenAPI 3.1 document with the interfaces of every Agent in the namespace, or of one [Application](application.md)'s Agents. Paths, operation IDs, and schemas are prefixed with the agent's name. It reads the ConfigMap `crewkube-catalog`, which the operator keeps current; you need permission to read it.
