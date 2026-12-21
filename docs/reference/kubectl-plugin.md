# kubectl crewkube

```text
kubectl crewkube call <agent> <interface>/<version> --caller <serviceaccount> [-f <file>|-] [-n <namespace>]
```

Creates a 10-minute token for the caller ServiceAccount, port-forwards to a ready Pod of the agent, sends the input from the file or standard input, and prints the output. An error status is printed with its problem details. You need permission to create tokens for the ServiceAccount and to port-forward to Pods.
