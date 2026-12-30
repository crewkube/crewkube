# 4. Call it

## From your machine

```sh
echo '{"prompt":"Say hello"}' | kubectl crewkube call hello ask/v1 --caller demo-caller -f -
```

```json
{"text":"Hello! How can I help you today?"}
```

An Agent without `interfaces` has one default interface: `ask`, version `v1`, at `POST /v1/interfaces/ask/v1`. Its input is `{"prompt": string}`, its output `{"text": string}`. `--caller` names the ServiceAccount the plugin calls as.

A caller that is not allowed is refused before the model sees anything:

```sh
kubectl create serviceaccount stranger
echo '{"prompt":"Say hello"}' | kubectl crewkube call hello ask/v1 --caller stranger -f -
# error: the agent answered 403 Forbidden: {"title":"Forbidden","status":403,"detail":"the caller is not allowed","code":"Forbidden"}
```

## From a Pod

Your applications call an agent like any other service: an HTTP `POST` with JSON, and the caller's ServiceAccount token as a bearer token. The token's audience is `crewkube.com/<namespace of the agent>`; Kubernetes mounts such a token into a Pod when you ask for it:

```yaml title="client.yaml"
apiVersion: v1
kind: Pod
metadata:
  name: client
spec:
  serviceAccountName: demo-caller          # the allowed caller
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
              path: token                  # Kubernetes renews it before it expires
```

```sh
kubectl apply -f client.yaml
kubectl wait pod/client --for=condition=Ready
kubectl exec client -- sh -c 'curl -sS http://hello/v1/interfaces/ask/v1 \
  -H "Authorization: Bearer $(cat /var/run/crewkube/token)" \
  -H "Content-Type: application/json" \
  -d "{\"prompt\":\"Say hello\"}"'
```

```json
{"text":"Hello! How can I help you today?"}
```

One token works for every agent in the namespace; each agent decides for itself whether the caller is allowed. Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details with a stable `code` that says whether a retry helps ([HTTP API](../reference/http-api.md)).

Keep the `client` Pod: the next steps use it.

[Next: a typed interface](interfaces.md){ .md-button .md-button--primary }
