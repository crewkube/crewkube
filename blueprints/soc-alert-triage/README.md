# SOC alert triage

> Placeholder: the code follows once v0.2 is implemented.

**Use case.** Sort security alerts from a SIEM or an intrusion detection system into benign, suspicious, or incident, and send unsure ones to an analyst instead of guessing.

**Shows.**

- A decision interface with options `benign`, `suspicious`, `incident`
- `minConfidence` with `whenUnsure: suspicious`, so the model never guesses an incident away
- Alerts posted as asynchronous calls with an idempotency key; from v0.3 as CloudEvents, deduplicated by the gate
- A threat-intel lookup service as a read-only tool
- Decision metrics per option for the SOC dashboard

**Planned files.** `modelprovider.yaml`, `agent.yaml`, `sample-alerts/`, `README.md`.

**Needs.** v0.2.
