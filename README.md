# Court

Court watches the pods in a Kubernetes cluster and, when one fails, opens a GitHub issue in the workload's repository with everything needed to fix it: the pod's events, the last lines of each container's logs, and instructions an AI agent (or a person) can follow. When the pod recovers, Court closes the issue.

It saves the usual routine of `kubectl describe`, `kubectl logs`, copying the output into an issue and remembering to close it later.

> Court is at an early stage and only supports GitHub for now. Feedback and ideas are very welcome.

## How it works

Court runs four components in its own namespace, all installed by the Helm chart:

| Component | What it does |
| --- | --- |
| **Officer** | Kubernetes controller. Watches pods, detects failures and builds an incident report. It only reads the cluster. |
| **Court** | Worker. Turns each new incident into a GitHub issue, and closes it when the incident is resolved. |
| **Docket** | Redis. Carries the events between Officer and Court. |
| **Archive** | PostgreSQL. Stores the incidents and their state. |

```mermaid
flowchart LR
    pods[Pods] -- watch --> officer[Officer]
    officer -- incidents --> archive[(Archive<br>PostgreSQL)]
    officer -- incident.created<br>suit.close.requested --> docket[(Docket<br>Redis Streams)]
    docket --> court[Court]
    court -- suits --> archive
    court -- open / close issues --> github[GitHub]
```

1. A pod fails.
2. Officer collects its events and logs, stores an incident in Archive and publishes an event on Docket.
3. Court opens an issue in the pod's repository and tracks it (a *suit*).
4. Someone, or an AI agent, fixes the problem.
5. Officer checks the open suits every 30 seconds. When the pod has recovered (or is gone), it asks Court to close the suit, which closes the issue.

### What counts as a failure

Pods are only checked once they are 30 seconds old, to skip normal startup. A pod has failed when:

- a container exited with a non-zero code;
- a container is stuck in `CrashLoopBackOff`, `ImagePullBackOff`, `ErrImagePull` or `RunContainerError`;
- the pod phase is `Failed`;
- the pod has been running for over a minute without becoming ready.

### When an issue is closed

- The pod was deleted, or recreated (same name, new pod).
- The pod completed successfully, or has been running and ready for 2 minutes with no failing containers. The wait keeps a pod that crashes every few minutes from closing and reopening issues on every restart.

If the pod fails again after its issue was closed, Court reopens the suit and opens a new issue with the new logs and events.

### Which repository gets the issue

Court reads the `court.dev/repository` annotation of the pod:

```yaml
metadata:
  annotations:
    court.dev/repository: https://github.com/your-org/your-repo
```

Pods without it are ignored, and so are the pods in Court's own namespace.

## Getting started

1. Create the namespace:

    ```bash
    kubectl create namespace court
    ```

2. Create a GitHub token with **Issues: read and write** on the repositories Court should open issues in (a fine-grained token limited to those repositories is the safest), and store it in a secret:

    ```bash
    kubectl create secret generic vcs-tokens \
      --from-literal=GITHUB_TOKEN=<github_pat_...> \
      -n court
    ```

3. Install the chart:

    ```bash
    helm repo add court https://ghdrope.github.io/court
    helm repo update
    helm install court court/court --namespace court
    ```

To try it out step by step, including a failing workload whose issue gets fixed and closed, see [court-examples](https://github.com/ghdrope/court-examples).

> The issues include the logs of the failing containers. If a workload might log secrets or personal data, don't point it at a public repository.

## Configuration

The main values of the chart:

| Value | Default | Description |
| --- | --- | --- |
| `officer.clusterName` | `local-cluster` | Name shown in the issues, to tell clusters apart |
| `court.github.existingSecret` | `vcs-tokens` | Secret with the GitHub token |
| `court.github.existingSecretKey` | `GITHUB_TOKEN` | Key of the token in that secret |
| `archive.auth.password` | `postgres` | PostgreSQL password, for testing only |
| `archive.auth.existingSecret` | | Secret with a `POSTGRES_PASSWORD` key, to use instead of `archive.auth.password` |
| `archive.persistence.enabled` | `true` | Keep PostgreSQL data on a volume; `false` uses an `emptyDir`, for testing |
| `archive.persistence.size` | `10Gi` | Size of the PostgreSQL volume |
| `networkPolicy.enabled` | `true` | Only Officer and Court can reach PostgreSQL and Redis (needs a CNI that enforces NetworkPolicies) |

### Upgrading to chart 0.7.0

Charts up to 0.6.0 mounted the PostgreSQL volume on a path the image no longer uses, so the data lived in the container and was lost on every restart of the archive pod. 0.7.0 fixes the mount and moves to PostgreSQL 19 and Redis 8.12. Since the old volumes hold no data, there is nothing to migrate: `helm upgrade` is enough.

## Reliability

- **No lost events.** Court acknowledges an event only after handling it. If handling fails (GitHub or the database is down) or Court crashes, the event is delivered again after a minute, to any Court replica. After 5 failed attempts it is moved to a dead-letter stream (`incident.created.dead`, `suit.close.requested.dead`) instead of being retried forever:

    ```bash
    kubectl exec -n court deploy/docket -- redis-cli XRANGE incident.created.dead - +
    ```

- **Restarts.** Officer checks every open suit as soon as it starts, so pods that recovered or were deleted while it was down get their issues closed.
- **Health probes.** Officer and Court serve `/healthz` (liveness) and `/readyz` (readiness: database and Redis reachable) on port 8081, used by the chart's probes.
- **Least privilege.** Officer can only read pods, their logs and events, and the NetworkPolicies only let Officer and Court reach PostgreSQL and Redis.
- **GitHub errors are classified** (authentication, permissions, not found, validation, rate limit, server, network), so the logs show whether a failure is temporary and worth retrying.

### Known limitations

- GitHub is the only supported VCS. The VCS client is an interface, so GitLab and others can be added without changing the rest.
- Incidents are tracked per pod: a Deployment whose replicas all fail opens one issue per pod.
- Officer runs as a single replica: it has no leader election, so a second replica would report every incident twice.
- If Court creates an issue but fails to save its URL, the retry opens a second issue for the same incident.

## Development

```bash
make build-all   # build the officer and court binaries
make test-unit   # run the unit tests
make lint
```

`hack/debug/` has a Docker Compose setup with Redis and PostgreSQL for running both components locally.

## License

[Apache License 2.0](LICENSE)
