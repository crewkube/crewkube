# Call from the cluster

## 11. Call it from another Pod

So far the plugin called the agent from your machine. In the cluster, your applications call it like any other service: with their ServiceAccount token as a bearer token and the input as the body. The token's audience is `crewkube.com/<namespace of the agent>`; one token works for every agent in that namespace.

This Pod runs as `demo-caller`, the allowed caller, and mounts such a token:

```yaml title="client.yaml"
apiVersion: v1
kind: Pod
metadata:
  name: client
spec:
  serviceAccountName: demo-caller        # the allowed caller
  containers:
    - name: curl
      image: curlimages/curl:8.11.1
      command: ["sleep", "infinity"]
      volumeMounts:
        - name: crewkube-token
          mountPath: /var/run/crewkube
  volumes:
    - name: crewkube-token
      projected:
        sources:
          - serviceAccountToken:
              audience: crewkube.com/demo  # crewkube.com/<namespace of the agent>
              path: token
```

```sh
kubectl apply -f client.yaml
kubectl wait pod/client --for=condition=Ready
kubectl exec client -- sh -c 'curl -sS http://hello/v1/interfaces/summarize/v1 \
  -H "Authorization: Bearer $(cat /var/run/crewkube/token)" \
  -H "Content-Type: application/json" \
  -d "{\"subject\":\"Invoice\",\"body\":\"Please send me a copy.\"}"'
```

```json
{"summary":"The customer asks for a copy of an invoice.","urgent":false}
```

`hello.yaml` does not change in this step.

The same token reads the agent's contract, so client code can be generated from it:

```sh
kubectl exec client -- sh -c 'curl -sS http://hello/v1/openapi.json \
  -H "Authorization: Bearer $(cat /var/run/crewkube/token)"'
```

`GET /v1/interfaces` lists the interfaces the caller may call. Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details with a stable `code`; see the [reference](../reference/index.md#http-api).
