# Kubernetes

Read the pod state and the events of allowlisted Kubernetes namespaces.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  kubernetes:
    kind: kubernetes
    base_url: https://kubernetes.example.internal:6443
    # Use a ServiceAccount with a Role and RoleBinding in each allowlisted
    # namespace. Grant list on pods and events. Add get on replicasets in apps
    # to read the Deployment of an event. Do not grant secret, log, or exec
    # access.
    # auth:
    #   scheme: bearer
    #   token_file: /run/secrets/kubernetes_reader_token

services:
  - id: example
    display_name: Example
    sources:
      kubernetes:
        source: kubernetes
        namespaces: [media]
        # The selector applies to the pods. An event is evidence when it names
        # a selected pod, a direct owner of the pod, the owner of that owner,
        # or a workload object of this list.
        label_selector: app=media
        # Optional. State the workload objects of the service as Kind/name.
        # Without this list, an event of a workload of another kind outside the
        # scope keeps the read incomplete with identity_unverified.
        # workloads: [Deployment/media-api]
        page_limit: 200
        restart_warning: 5
        include_message: false
        # Set the --event-ttl value of the API server. Its default is 1h.
        event_retention: 1h
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a ServiceAccount with a Role and RoleBinding in each allowlisted namespace.
The Role example below grants `list` on `pods` and `events` and `get` on
`replicasets` in the `apps` group. The `replicasets` rule reads the Deployment
of an event. It is optional: without it, the adapter names the missing
permission in the outcome. Do not grant `pods/log`, `pods/exec`, `secrets`, or
a cluster-wide list.

## Behavior

The Kubernetes adapter reads pod state and core v1 events from the API server of
Kubernetes v1.36.8. The live record VR-0016 checked the pod read of release
v0.4.0 against a real k3s server. No live event read ran. The adapter has this
behavior:

- The binding gives one allowlist of namespaces. The adapter sends one
  `GET /api/v1/namespaces/{namespace}/pods` list and one
  `GET /api/v1/namespaces/{namespace}/events` list for each allowlisted
  namespace. It never sends a cluster-wide list, and no tool argument can change
  the namespace, label selector, or path.
- The binding label selector is optional. The adapter sends it as the
  `labelSelector` query parameter of the pod list and does not read a pod
  outside that selector.
- An event does not have the labels of its pod, so the event list has no
  labels selector. When `label_selector` is set, the adapter lists the selected
  pods of the namespace and reads the objects that can hold them. An event is
  evidence only for an object of the service. The next table gives the rule.
  Without a selector, each event of the allowlisted namespaces is evidence.
- The rule for a service with a label selector:

<!-- markdownlint-disable MD013 -->

  | involvedObject of the event | Data the adapter read | Result |
  | --- | --- | --- |
  | A selected pod | The pod list with the selector | Evidence |
  | A direct owner of a selected pod: ReplicaSet, StatefulSet, DaemonSet, Job | `metadata.ownerReferences` of the pod | Evidence |
  | The owner of such a ReplicaSet, usually a Deployment | `GET /apis/apps/v1/namespaces/{namespace}/replicasets/{name}` by name | Evidence. Needs `get` on `replicasets` in the `apps` group |
  | A workload object that the binding names in `workloads` | The binding | Evidence. Needs no extra permission |
  | A pod outside the selector | The pod list | Not evidence. `identity_unverified`, and the read is incomplete |
  | A ReplicaSet or a Job outside the scope | The pod list and the ReplicaSet read | Not evidence. `identity_unverified`, because it can be a child of a workload of the service with no pod now. The adapter does not read the owner of an unknown ReplicaSet or Job |
  | A Deployment, StatefulSet, DaemonSet, or CronJob outside the scope, with `workloads` set, and the owner of each ReplicaSet of the pods known | The pod list, the ReplicaSet read, and `workloads` | Not evidence. Another workload, and the read stays complete |
  | The same kinds without `workloads`, or with `workloads` and a ReplicaSet of the pods with an unknown owner | The pod list and the ReplicaSet read | Not evidence. `identity_unverified`, because the scope can miss a workload of the service |
  | A kind outside the known workload set, for example a Service, a HorizontalPodAutoscaler, a PersistentVolumeClaim, a PodDisruptionBudget, or a custom controller | The event record | Not evidence. `identity_unverified`, because such an object can concern the service |
  | A Node | The event record | Not evidence. A node holds no pod of the service, and the read stays complete |
  | A Deployment that `workloads` does not name, after a ReplicaSet read with HTTP 403, when `workloads` is absent or does not name the owner of a ReplicaSet of the pods | HTTP 403 | Keeps the scope of the pods. `identity_unverified` and a sentence that names the missing permission |

  The adapter reads at most 8 ReplicaSets for one read. These reads have a
  separate bound, so they cannot stop a page walk. A read that stops at this
  bound or that fails with a code other than 403 keeps a workload event
  unverified, because the scope can miss a workload of the service. After HTTP
  403, `workloads` names the owner of a ReplicaSet when it holds
  `Deployment/<name>` and the ReplicaSet is `<name>-<hash>`, which is the name
  that the Deployment controller gives. The controller cuts a long Deployment
  name, so a ReplicaSet with a name of 253 characters keeps an unknown owner. A
  list that misses the Deployment of a selected pod therefore gives
  `identity_unverified`, not a complete read.

<!-- markdownlint-enable MD013 -->

- The optional key `workloads` holds one `Kind/name` value for each workload
  object of the service. It accepts the kinds Deployment, ReplicaSet,
  StatefulSet, DaemonSet, Job, and CronJob. It refuses another kind, for example
  a Pod, a Service, or a custom kind such as an Argo Rollout. The kind is case
  sensitive, and the value holds no space. The name is a DNS subdomain of 1 to
  253 characters, so it can hold dots. The list must name each workload object
  that can hold a pod of the service, because the adapter does not list the
  ReplicaSets of a named Deployment or the Jobs of a named CronJob.

- Each list follows `metadata.continue` with a `limit` from the binding. The
  adapter sends at most 10 pages for one list and 40 list requests for one read.
  It stops with `pagination_unverified: true` and reports a partial read when a
  token remains at either bound.
- HTTP 401 stops the read with `authentication_failed`. HTTP 403 on the first
  page of a namespace makes that namespace forbidden and keeps the other
  namespaces; the read reports `partial_fetch`. HTTP 410 on a page with a
  continue token restarts that list once from page one, then reports a partial
  read if the second walk also expires. A failure of a later page keeps the
  pages that the adapter already read and reports `partial_fetch`.
- A pod list gives `resource_state` items. The state attribute is `pending`,
  `running`, `succeeded`, `failed`, or `unknown` from `status.phase`. The adapter
  reports readiness, the summed container restart count, a restarting flag, the
  container count, the terminating flag, and dropped label and annotation
  counts. A cut of this item set keeps a pod that is not healthy before a
  healthy pod, and sets `truncated`. It does not show pod names, labels,
  annotations, container names, or container messages. The pod body can hold
  environment values, so it stays out of the source cache through
  `httpx.WithoutStore`.
- `attributes.restarting` is true only for a pod that restarted and is not at
  rest: the pod is not ready, and either a container waits to start again or a
  container finished within the last ten minutes. A `succeeded` or `failed` pod
  is never restarting. The lifetime count stays in
  `attributes.restart_count`, so a restart of last month keeps the count and
  does not read as a restart in progress.
- The attributes `exit_code`, `termination_reason`, `restart_reason`, and
  `waiting_reason` come from one container. A container with a non-zero exit
  code comes first, then a container that waits. `init_container: true` marks an
  init container. `exit_code` is the exit code of the last termination of that
  container. `termination_reason` is the reason of that termination when the
  restart count of the container is zero. `restart_reason` is the same reason
  when the restart count is above zero. A container without a restart has no
  `restart_reason`. A completed init container explains no failure, so it has no
  reason and no exit code.
- A failed pod has severity `error`. A pending pod, a not-ready pod, and a
  running pod at or above `restart_warning` have severity `warning`. Other known
  pod states have severity `info`. The restart count is a current counter, not
  a history.
- A pod has no source time. Its `observed_at` is the collection time of the
  response, with `collection_derived` time quality.
- A missing pod is not proof that the operator deleted it. A deleted pod cannot
  appear in a list; its absence is a fact about the list only.
- An event list gives `event` items with `observed_at` from the first valid
  field of `series.lastObservedTime`, `eventTime`, `lastTimestamp`,
  `firstTimestamp`, and `creationTimestamp`. `attributes.observed_at_field` names
  the field. When the last observation of a repeated event is after the window,
  the adapter uses the first observation if it is in the window. When the two
  observations are on each side of the window, the read is partial. A `Warning`
  event has severity `warning`, a `Normal` event has `info`, and an unknown type
  has `unknown`. The adapter reports the event type, the reason, the involved
  object class, the series or event count, and `stored_at` from
  `metadata.creationTimestamp`.
- An event without a valid time is counted in `unknown_time_records` and makes
  the read partial. An event outside the requested window is not evidence. An
  event record without an identity is discarded, and a discarded record makes
  the read incomplete with `partial_invalid_records`.
- The event reason is text of the source. It is redacted and bounded to 128
  characters. A container waiting reason or termination reason outside the known
  list becomes `unknown`. The event message enters the
  evidence only when `include_message` is true. It is redacted, bounded to 512
  characters, and marks the item `truncated` when cut.
- The API server keeps events for about one hour. `event_retention` accepts a
  value from 1h to 168h and defaults to 1h. A window that starts before the
  configured retention makes the read incomplete with `retention_limited`. The
  adapter sends an event item only when the API returns it.
- The adapter never sends a request to a secret, log, or exec route. Grant a
  read-only Role and RoleBinding in each allowlisted namespace for pods and
  events. Add `get` on `replicasets` in the `apps` group to read the Deployment
  of an event. This one rule is optional: without it, the adapter keeps the
  scope of the pods and names the missing permission in the outcome. For
  example, in namespace `media`:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: homelab-evidence-reader
  namespace: media
rules:
  - apiGroups: ["apps"]
    resources: ["replicasets"]
    verbs: ["get"]
  - apiGroups: [""]
    resources: ["pods", "events"]
    verbs: ["list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: homelab-evidence-reader
  namespace: media
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: homelab-evidence-reader
subjects:
  - kind: ServiceAccount
    name: homelab-evidence
    namespace: observability
```

Use one Role and RoleBinding for each allowlisted namespace. Do not grant
`pods/log`, `pods/exec`, `secrets`, or a cluster-wide list.
