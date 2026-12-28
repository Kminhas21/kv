# kv: a key-value store and VM control plane simulator

A small, working model of how a **VM-as-a-Service control plane** works, written in Go
and deployed on Kubernetes. You ask for a virtual machine; a controller records that
request in a durable key-value store, picks a host with spare capacity, asks a
(simulated) hypervisor to build it, and keeps watching until reality matches what you
asked for. You can break any part on purpose (crash the controller, crash the
database, make the hypervisor slow, down, or "succeed but never answer"), and the
system recovers without creating duplicate VMs.

It was built as a learning project to prepare for a VM-as-a-Service internship. Every
component is a deliberately small stand-in for a real production system, and the
docs say what the real system does differently.

**Contents:**
[What it demonstrates](#what-it-demonstrates) ·
[Architecture](#architecture) ·
[How a VM gets created](#how-a-vm-gets-created) ·
[Repository layout](#repository-layout) ·
[Prerequisites](#prerequisites) ·
[Run the tests](#1-run-the-tests-no-setup) ·
[Run locally](#2-run-the-services-locally-no-kubernetes) ·
[Run on kind](#3-run-on-a-local-kubernetes-cluster-kind) ·
[Break it on purpose](#break-it-on-purpose) ·
[Run on GKE](#4-run-on-google-kubernetes-engine-costs-money) ·
[Configuration](#configuration) ·
[HTTP APIs](#http-apis) ·
[Observability](#observability) ·
[Testing and CI](#testing-and-ci) ·
[Benchmarks](#benchmarks) ·
[Mock vs production](#mock-vs-production) ·
[Status and limitations](#status-and-known-limitations) ·
[Troubleshooting](#troubleshooting) ·
[Further reading](#further-reading)

---

## What it demonstrates

These are the ideas the project exists to make concrete. Each one is something real
control planes (Kubernetes, vSphere automation, OpenStack Nova, KubeVirt) depend on.

| Idea | What it means here |
|---|---|
| **Desired vs observed state** | The API only records what you *want* (`desired_power=ON`). A background reconciler compares that with what the hypervisor *reports* and takes one corrective step at a time until they match. |
| **Async APIs** | `POST /vms` returns `202 Accepted` with an operation ID immediately. Nothing slow happens in the request path. |
| **Idempotency** | Every create carries an `Idempotency-Key`. Retrying the same request returns the same VM; reusing a key with a different body is rejected (`422`). |
| **"Timed out" is not "failed"** | If the hypervisor call times out, the operation becomes `UNKNOWN`, not `FAILED`. The reconciler then looks the VM up by a stable **external ID** and adopts it if it was actually created. Exactly one VM exists at the end. |
| **Stateless controller, state in the store** | vmctl keeps nothing in memory that matters. Kill it at any moment and the next replica resumes from kv, polling the saved task instead of creating again. |
| **Optimistic concurrency (CAS)** | Every write to kv says which version it read (`If-Match`). A conflict means "re-read and try again", never "overwrite". Capacity reservations on hosts work the same way, so hosts can't be oversubscribed. |
| **Leader election with a lease** | vmctl runs 3 replicas. All serve the API; only the one holding a TTL'd lease key in kv runs the reconciler. If the leader dies, its lease expires and another replica takes over. |
| **Durability** | kv appends every write to a write-ahead log (WAL), fsyncs it (with group commit), replays it on restart, takes snapshots and compacts old log segments. On Kubernetes its data lives on a PersistentVolume, so deleting the pod loses nothing. |
| **Self-healing on Kubernetes** | Liveness, readiness and startup probes, resource limits, ConfigMap-driven settings, StatefulSet vs Deployment. A scripted demo kills pods and shows recovery. |

## Architecture

Three services and two tools, all built from this one Go module into one container image.

```
   you: vmcli / curl
          |
          v
  +----------------+   reads/writes state (CAS)   +--------+   append + fsync   +-------+
  |  vmctl  x3     | <--------------------------> |   kv   | -----------------> |  WAL  |
  |  REST API      |   leader lease (leases/vmctl)|        |   snapshots        | (disk)|
  |  scheduler     |                              +--------+                    +-------+
  |  reconciler    |
  |  (leader only) |   provider API (async tasks) +----------+
  |                | ---------------------------> |  mockhv  |  fake VMs, tasks,
  +----------------+                              +----------+  fault switches
```

| Service | Port | Runs as (Kubernetes) | Plays the role of |
|---|---|---|---|
| **kv** (`cmd/kv`) | 8080 | StatefulSet, 1 replica, PersistentVolumeClaim | **etcd**: HTTP key-value store with per-key versions, `If-Match` compare-and-swap, JSON-lines WAL with replay, group-commit fsync, key TTLs, snapshots and WAL segment compaction |
| **mockhv** (`cmd/mockhv`) | 8081 | Deployment, 1 replica | **vCenter / libvirt**: a fake hypervisor whose create/power/delete calls are async tasks you poll, plus fault switches (outage, failure rate, create delay, lost responses) |
| **vmctl** (`cmd/vmctl`) | 8090 | Deployment, 3 replicas | **the control plane** (in Kubernetes terms: apiserver + scheduler + controller): VM REST API, first-fit scheduler, reconciler, kv-backed leader lease |

| Tool | What it does |
|---|---|
| **vmcli** (`cmd/vmcli`) | Command-line client for all three services: create and watch VMs, read raw kv keys, inspect the hypervisor, flip fault switches |
| **kvbench** (`cmd/kvbench`) | Load generator for kv (concurrent GET/PUT, reports ops/s and latency percentiles) |

The hypervisor is reached through a Go interface (`internal/vm/hypervisor.go`). That
interface is exactly where a real vSphere (govmomi) or libvirt driver would plug in.

## How a VM gets created

1. **Request.** `POST /vms` with `{name, cpu, memory_mb}` and an `Idempotency-Key`
   header. vmctl validates the spec and claims `idem/<key>` in kv with a create-only
   write, so two identical concurrent requests can't both win.
2. **Record intent.** vmctl writes the VM (`desired_power=ON`, `phase=Pending`, a fresh
   `external_id`) and an operation (`CREATE`, `PENDING`) to kv, then answers
   `202 {vm_id, operation_id}`. No hypervisor call has happened yet.
3. **Reconcile, one step per tick** (every 2s, on the leader only):
   1. **Schedule:** reserve capacity on the first host that fits (CAS on the host
      record), then set the VM's `host_id`. If nothing fits, the VM stays `Pending`
      with an "unschedulable" error, like a Kubernetes pod stuck in Pending.
   2. **Look before you create:** ask the hypervisor "do you already have a VM with
      this external ID?" If yes, adopt it.
   3. **Create:** submit the create task and save the task ID in kv *immediately*.
      On timeout, mark the operation `UNKNOWN` and stop for this tick.
   4. **Poll** the task until it succeeds; record the hypervisor's VM ID.
   5. **Power on** if desired is ON and observed is OFF.
   6. **Observe:** refresh `observed_power` and `last_observed_at`. During a hypervisor
      outage, observed becomes `UNKNOWN` and desired state is left alone ("can't see
      it" never means "it's gone").
   7. **Converged:** desired matches observed, the operation is `SUCCEEDED`, the phase
      is `Running`.

Phases: `Pending` → `Provisioning` → `Running` (plus `Stopped`, `Migrating`,
`Deleting`, `Deleted`, `Failed` for the lifecycle operations that are still planned).

All state lives in kv under these key prefixes: `vms/`, `ops/`, `hosts/`, `idem/`,
and `leases/vmctl`. Three hosts are seeded at startup: `host-1` and `host-2` with 16
CPU / 32 GiB, `host-3` with 8 CPU / 16 GiB.

## Repository layout

```
cmd/
  kv/        kv server main (reads env vars, opens the WAL, serves HTTP)
  mockhv/    fake hypervisor main
  vmctl/     control plane main (seeds hosts, runs lease + reconciler + API)
  vmcli/     manual-testing CLI
  kvbench/   kv load generator
internal/
  kv/        store (map + WAL + revisions), group commit, TTL, snapshots, HTTP server, metrics
  kvclient/  typed Go client for kv (maps 404/409 to typed errors, validates keys)
  mockhv/    hypervisor simulation: inventory, async tasks, fault switches, HTTP server
  hvclient/  HTTP client for mockhv, behind vmctl's Hypervisor interface
  vm/        domain types, repository over kv, scheduler, reconciler, lease, API, metrics
  serve/     shared HTTP server runner (timeouts, graceful shutdown on SIGTERM)
k8s/
  base/        namespace, ConfigMap, kv StatefulSet, mockhv and vmctl Deployments, Services
  overlays/    kind (adds FAULTS=1 for the self-heal demo) and gke (registry image)
  monitoring/  Prometheus + Grafana with a prebuilt dashboard
  kind-config.yaml   1 control-plane node + 2 workers
infra/       Terraform for GKE Autopilot: network, cluster and registry modules, envs/dev
scripts/demo.sh      guided end-to-end walkthrough on kind, with PASS/FAIL checks
docs/adr/    architecture decision records
docs/benchmarks.md   measured performance numbers
SPEC.md      full design and API contracts       PLAN.md   build order and ticket tables
CONTEXT.md   domain vocabulary                   .scratch/vmaas-sim/issues/   one ticket per step
Dockerfile   one multi-stage build -> one distroless image with all binaries
Makefile     every workflow below
```

## Prerequisites

| For | You need |
|---|---|
| Tests and local runs | [Go 1.26](https://go.dev/dl/) (the module pins `go 1.26.5`) |
| kind cluster | Docker (Docker Desktop on Windows/macOS), [kind](https://kind.sigs.k8s.io/), [kubectl](https://kubernetes.io/docs/tasks/tools/), GNU `make`, `bash` |
| GKE | Everything above, plus the [gcloud CLI](https://cloud.google.com/sdk/docs/install) with `gke-gcloud-auth-plugin`, [Terraform](https://developer.hashicorp.com/terraform/install), and a GCP project with billing enabled |

**Windows:** run everything from **Git Bash**. The Makefile sets `MSYS_NO_PATHCONV=1`
so Git Bash doesn't rewrite `/unix/paths` in docker and kubectl arguments; set it
yourself if you run those commands by hand.

Get the code:

```sh
git clone https://github.com/Kminhas21/kv.git
cd kv
```

## 1. Run the tests (no setup)

```sh
go test ./...      # unit tests + an in-process system harness
make test          # go vet ./... then go test ./...
```

The system harness (in `internal/vm`) starts real kv, mockhv and vmctl as in-process
HTTP servers wired together and steps the reconciler by hand. It covers the
interesting scenarios end to end: create to Running, duplicate requests, lost
responses, restarting vmctl mid-provisioning, hypervisor outage, and unschedulable
VMs. No cluster, Docker or network is needed.

CI also runs the tests with the race detector (`go test -race ./...`). That needs cgo
and a C compiler, which most Windows setups lack; on Linux or macOS you can run it
locally.

## 2. Run the services locally (no Kubernetes)

The quickest way to poke at the system. Open four terminals in the repo root.

```sh
# terminal 1: the store. Writes its WAL to ./kv.wal (git-ignored).
go run ./cmd/kv

# terminal 2: the fake hypervisor
go run ./cmd/mockhv

# terminal 3: the control plane (defaults point at localhost:8080 and :8081)
go run ./cmd/vmctl
```

Start kv before vmctl, or vmctl will wait and retry until kv answers. Every service
logs JSON lines (`log/slog`) to stderr.

In terminal 4, drive it with vmcli:

```sh
go run ./cmd/vmcli vm create -name web -cpu 2 -mem 1024   # prints vm_id, operation_id and the idempotency key
go run ./cmd/vmcli vm watch <vm-id>                       # prints every state change until Running
go run ./cmd/vmcli vm get <vm-id>                         # full VM record
go run ./cmd/vmcli vm list
go run ./cmd/vmcli op get <op-id>                         # operation status, attempts, last error
go run ./cmd/vmcli hosts                                  # capacity and reservations per host
go run ./cmd/vmcli hv vms                                 # what the hypervisor actually has
go run ./cmd/vmcli kv list vms/                           # the raw records vmctl stores
```

Run `go run ./cmd/vmcli` with no arguments for the full command list. Flags must come
before positional arguments. vmcli finds the services through `-vmctl`, `-kv` and
`-hv` flags, or the `VMCTL_ADDR`, `KV_ADDR` and `HV_ADDR` environment variables, and
defaults to `localhost:8090`, `:8080` and `:8081`.

Or use curl directly:

```sh
# kv: write, read (the version is in the ETag header), compare-and-swap
curl -i -X PUT localhost:8080/keys/greeting -d hello            # 201 Created, version in ETag
curl -i localhost:8080/keys/greeting                            # 200, body: hello
curl -i -X PUT -H 'If-Match: 999' localhost:8080/keys/greeting -d x   # 409 Conflict
curl -i -X PUT 'localhost:8080/keys/temp?ttl=5s' -d bye         # expires in 5s
curl 'localhost:8080/keys?prefix=vms/'                          # JSON list

# vmctl: create a VM (Idempotency-Key is required)
curl -i -X POST localhost:8090/vms -H 'Idempotency-Key: demo-1' \
  -d '{"name":"web","cpu":2,"memory_mb":1024}'                  # 202 {vm_id, operation_id}
curl localhost:8090/vms/<vm-id>
curl localhost:8090/hosts
```

To start over, stop kv and delete `kv.wal` (and `kv.snap` / `kv.wal.*` if a snapshot
was taken). mockhv keeps everything in memory and forgets it on restart, on purpose.

## 3. Run on a local Kubernetes cluster (kind)

```sh
make up          # create the kind cluster, build the image, load it, deploy, wait until Ready
make status      # pods, services and the kv volume claim
```

`make up` creates a cluster named `vmaas` (1 control-plane node and 2 workers),
builds `vmaas-sim:dev`, copies it into the nodes (no registry needed), applies
`k8s/overlays/kind`, and waits for every rollout. Everything runs in the `vmaas`
namespace, alongside Prometheus and Grafana.

Reach the services from your machine:

```sh
make forward     # port-forwards kv :8080, mockhv :8081, vmctl :8090,
                 # Grafana :3000 and Prometheus :9090. Leave it running; Ctrl+C stops it.
```

With that running, every vmcli and curl command from the local section works
unchanged. Open Grafana at <http://localhost:3000> (anonymous viewer) for the
`vmaas-sim` dashboard.

Run the guided demo:

```sh
make demo               # interactive: explains each step, pauses, then checks PASS/FAIL
DEMO_AUTO=1 make demo   # runs straight through, as a smoke test
```

The demo refuses to run unless kubectl's current context is `kind-vmaas`. Its steps:

0. **Starting point:** the pods and how they find each other through Service DNS.
1. **Request a VM and watch it converge** from Pending to Running.
2. **Retry with the same Idempotency-Key:** same IDs back, still one VM. A different
   body with the same key is refused.
3. **Lost response:** the hypervisor creates the VM but holds its answer longer than
   vmctl's timeout. The operation goes `UNKNOWN`, then the VM is found by external ID
   and adopted. Exactly one VM.
4. **Crash the control plane mid-provisioning:** SIGKILL the leader while a create task
   is in flight. After its lease expires, a new leader polls the saved task instead of
   creating again.
5. **Crash the database:** delete `kv-0`. The replacement pod gets the same name and
   the same volume, replays the WAL, and nothing is lost.
6. **Timed self-heal:** make kv crash, then hang, and time how long the probes take to
   restart it.
7. **Kill the leader mid-provisioning** with a graceful delete, and watch another
   replica take the lease and finish the VM.

Day-to-day targets:

| Command | What it does |
|---|---|
| `make redeploy` | after a code change: rebuild and load the image, restart the pods, wait |
| `make logs` | follow the logs of all vmctl replicas |
| `make status` | pods, services, volume claims |
| `make kind-down` | delete the cluster |

## Break it on purpose

With the services running (locally, or on kind with `make forward`):

```sh
go run ./cmd/vmcli hv faults                          # show the current fault switches
go run ./cmd/vmcli hv faults -outage=true             # hypervisor down: VMs go observed=UNKNOWN, desired stays ON
go run ./cmd/vmcli hv faults -outage=false            # recover
go run ./cmd/vmcli hv faults -fail-rate 0.3           # 30% of hypervisor calls fail; the reconciler retries
go run ./cmd/vmcli hv faults -create-delay 10s        # slow creates, so you can watch tasks in flight
go run ./cmd/vmcli hv faults -lost-responses 1        # next create succeeds but its response is lost
go run ./cmd/vmcli hv kill <hypervisor-vm-id>         # delete a VM behind vmctl's back (drift)
go run ./cmd/vmcli vm create -name huge -cpu 64 -mem 1024   # fits no host: stays Pending, unschedulable
```

On kind you can also kill pods directly, for example
`kubectl -n vmaas delete pod kv-0`, or delete the current leader (its name is the
value of kv key `leases/vmctl`) while a VM is provisioning.

Repairing drift (recreating a VM deleted out of band) is a planned ticket (19), so
don't expect a VM removed with `hv kill` to come back yet.

## 4. Run on Google Kubernetes Engine (costs money)

> **This creates billable cloud resources.** Run `make gke-down` at the end of every
> session and check the GCP console afterwards.

Terraform (`infra/`) creates a VPC, a GKE Autopilot cluster and an Artifact Registry;
Kustomize (`k8s/overlays/gke`) deploys the workloads.

```sh
# one-time bootstrap (APIs, auth, a versioned state bucket): see infra/README.md
make gke-up   PROJECT_ID=<your-project> TF_STATE_BUCKET=<your-bucket>
make gke-down PROJECT_ID=<your-project> TF_STATE_BUCKET=<your-bucket>
```

`gke-up` applies Terraform, builds and pushes the image, fetches cluster credentials,
deploys and waits for rollout. It also switches your current kubectl context to GKE;
the kind targets and the demo always pin `kind-vmaas`, so they won't touch GKE by
mistake.

`gke-down` first deletes the `vmaas` namespace and waits for the kv volume to be
released, because GKE (not Terraform) created that disk and `terraform destroy` alone
would leave it behind, still billing. Then it destroys everything Terraform made. The
state bucket is yours to delete by hand when you're done with the project.

Full instructions, the region variable and offline checks are in
[infra/README.md](infra/README.md).

## Configuration

Every service is configured with environment variables. On Kubernetes they come from
`k8s/base/configmap.yaml`; edit it, then restart the pods (`make redeploy`).

| Variable | Service | Default | Meaning |
|---|---|---|---|
| `ADDR` | all | `:8080` / `:8081` / `:8090` | listen address for kv / mockhv / vmctl |
| `WAL_PATH` | kv | `kv.wal` | WAL file; snapshots and older segments go next to it (`/data/kv.wal` in the cluster) |
| `WAL_FSYNC` | kv | `batch` | `batch`: group commit, a PUT is acknowledged after its batch is fsynced. `always`: fsync each write. `off`: never fsync (fast, unsafe on power loss) |
| `SNAPSHOT_EVERY` | kv | `100000` | take a snapshot and drop old WAL segments every N records; `0` disables |
| `TTL_SWEEP_INTERVAL` | kv | `1s` | how often expired keys are removed from memory (they read as missing immediately) |
| `FAULTS` | kv | unset | `1` enables `POST /debug/crash` and `POST /debug/hang` (kind overlay only) |
| `KV_ADDR` | vmctl, vmcli | `http://localhost:8080` | kv base URL (`http://kv:8080` in the cluster) |
| `HV_ADDR` | vmctl, vmcli | `http://localhost:8081` | mockhv base URL |
| `VMCTL_ADDR` | vmcli | `http://localhost:8090` | vmctl base URL |
| `HV_TIMEOUT` | vmctl | `3s` | timeout for each hypervisor call; must be shorter than `HANG_FOR` |
| `RECONCILE_INTERVAL` | vmctl | `2s` | time between reconcile ticks |
| `LEASE_TTL` | vmctl | `10s` | the leader lease expires this long after its last renewal |
| `LEASE_RENEW` | vmctl | `3s` | how often the leader renews; must be shorter than `LEASE_TTL` |
| `POD_NAME` | vmctl | hostname | replica identity in the lease (set from the pod name by the Downward API) |
| `TASK_DELAY` | mockhv | `2s` | how long each hypervisor task takes |
| `HANG_FOR` | mockhv | `10s` | how long a "lost response" holds the reply |

All servers use a 5s header-read timeout and a 1-minute idle timeout. There is
deliberately no overall read/write timeout, because kv writes wait on fsync and the
fault hooks hang on purpose.

## HTTP APIs

All responses are JSON except kv values, which are raw bytes. Errors are
`{"error": "..."}`. The complete contracts, data model and status codes are in
[SPEC.md](SPEC.md).

**kv** (`:8080`)

| Request | Result |
|---|---|
| `PUT /keys/{key}` (body = value, max 1 MiB) | `201` created / `200` updated, new version in `ETag`. Optional `If-Match: <version>` (`0` = create only, `409` on mismatch) and `?ttl=5s` |
| `GET /keys/{key}` | `200` value + `ETag`, or `404` |
| `DELETE /keys/{key}` | `204`, `404`, or `409` with a stale `If-Match` |
| `GET /keys?prefix=p` | `[{key, value, version}]` sorted by key |
| `GET /healthz`, `/readyz`, `/metrics` | probes and Prometheus metrics |

Keys may contain `/` but not `.`/`..` segments, empty segments (`a//b`), a trailing
slash, or be empty (`400`). A value over 1 MiB gets `413`.

**vmctl** (`:8090`)

| Request | Result |
|---|---|
| `POST /vms` + `Idempotency-Key` header, body `{name, cpu, memory_mb}` | `202 {vm_id, operation_id}`; same key + same body returns the same IDs; same key + different body `422`; invalid spec `422`; invalid key `400` |
| `GET /vms`, `GET /vms/{id}` | VM records: spec, desired/observed power, phase, host, provider IDs, last error, timestamps |
| `GET /operations/{id}` | type, status (`PENDING`, `RUNNING`, `SUCCEEDED`, `FAILED`, `UNKNOWN`), attempts, last error |
| `GET /hosts` | totals, reservations |
| `GET /healthz`, `/readyz`, `/metrics` | probes and Prometheus metrics |

**mockhv** (`:8081`): `POST /tasks/create-vm`, `GET /tasks/{id}`,
`GET /vms[?external_id=]`, `GET /vms/{id}`, `POST /vms/{id}/power-on|power-off|relocate`,
`DELETE /vms/{id}[?out_of_band=true]`, `GET|PUT /faults`, plus probes and `/metrics`.
It deliberately does **not** de-duplicate creates, just like a real hypervisor:
preventing duplicates is the control plane's job.

## Observability

- **Logs:** structured JSON (`log/slog`) from every service, with fields such as
  `vm_id`, `op_id`, `step`, `attempt`, `provider_task_id` and `err`. On kind,
  `make logs` follows all vmctl replicas.
- **Metrics:** each service serves Prometheus metrics on `/metrics`. Highlights:
  - kv: `http_request_duration_seconds`, `wal_fsync_duration_seconds`,
    `wal_batch_records`, `wal_replay_duration_seconds`, `kv_keys`
  - vmctl: `reconcile_total` (by outcome), `reconcile_duration_seconds`, `leader`
    (1 on the replica holding the lease)
- **Dashboard:** on kind, Prometheus and Grafana are deployed from `k8s/monitoring/`.
  The `vmaas-sim` dashboard shows kv request rate and p99 latency, WAL fsync p99,
  records per fsync batch, key count, reconcile ticks by result, and which pod is
  leader.

## Testing and CI

| Layer | Where | What |
|---|---|---|
| Store tests | `internal/kv` | CAS, create-only, prefix list, WAL replay, torn last line, versions after replay, group commit, TTL, snapshots, body limit, key validation |
| Client tests | `internal/kvclient` | error mapping, key validation, no redirect following |
| System harness | `internal/vm` | real kv + mockhv + vmctl in-process, reconciler stepped with `Tick()`: idempotency, lost responses, restart mid-task, outage, scheduling, leader lease, graceful shutdown, startup seeding |
| Service tests | `internal/mockhv`, `internal/serve` | hypervisor tasks and faults; server timeouts and shutdown |
| CLI tests | `cmd/vmcli`, `cmd/kvbench` | command behavior against test servers |
| Cluster demo | `scripts/demo.sh` | what only Kubernetes can show: PVC survival, pod kills, probes, lease takeover |

Tests drive the system only through public interfaces and never sleep waiting for
timers. GitHub Actions (`.github/workflows/ci.yml`) runs on every push and pull
request:

- `go vet ./...`, `go test -race ./...`, and a single-iteration benchmark run so
  benchmarks keep compiling;
- `docker build`;
- `terraform fmt -check` and `terraform validate` for `infra/`.

## Benchmarks

```sh
make bench                       # in-process store benchmarks (includes a 1M-record replay; slow)
go run ./cmd/kvbench -c 64 -d 10s -reads 100   # HTTP load against a running kv
go run ./cmd/kvbench -reads 0                  # writes only
```

Measured on a laptop (details, methodology and raw runs in
[docs/benchmarks.md](docs/benchmarks.md)):

| Target | Result |
|---|---|
| 50K reads/s | **met**: about 72K/s |
| p99 read latency < 1ms | **not met**: about 3.8ms |
| 14K durable writes/s (`WAL_FSYNC=batch`) | **met**: about 26K/s |
| replay 1M records < 3s | **met**: about 2.2s |

These numbers were recorded with a kind cluster running on the same machine, so
they're for comparing changes, not for quoting; a re-run on an idle machine is
pending.

## Mock vs production

| This project | Production | Why it matters |
|---|---|---|
| kv: one node, WAL with group-commit fsync, snapshots, TTL | etcd: 3-5 members replicated with Raft, watch streams | Losing the store loses the fleet's desired state; Raft survives node loss |
| `If-Match` compare-and-swap | etcd transactions, Kubernetes `resourceVersion`, row versions in SQL | The same optimistic-concurrency idea everywhere |
| Reconciler polls every 2s | Watches (event streams) + periodic resync, work queues, rate-limited retries with backoff | Lower latency and less load on the store |
| 3 replicas, one leader via a kv lease | Kubernetes Lease objects, or sharded ownership with leases and fencing tokens | Without fencing, a paused old leader can still act after a new one takes over |
| mockhv | vCenter (async `Task` objects, PropertyCollector), libvirt on KVM hosts, KubeVirt | The async task + "look up before retry" pattern is how vSphere automation is written |
| External ID | vSphere `instanceUuid` or a tag, libvirt domain UUID | The de-duplication key must live on the hypervisor object itself |
| First-fit over 3 hosts | vSphere DRS, OpenStack Nova filters and weighers, Kubernetes scheduler plugins | Real placement weighs affinity, NUMA, overcommit and failure domains |
| `kubectl port-forward` | Ingress/Gateway with TLS, OIDC and RBAC | |

Out of scope on purpose: real hypervisors, replication/consensus, gRPC, a UI,
auth/multi-tenancy, networking and storage for VMs, real live migration.

## Status and known limitations

**Built:** kv (versions, CAS, WAL with replay, group-commit fsync, TTL, snapshots and
compaction, request limits), mockhv with fault injection, the vmctl create path with
idempotency keys, first-fit scheduling, provisioning and observation, the leader
lease, graceful shutdown, probes, Prometheus/Grafana, Terraform for GKE, and CI.

**Not built yet** (tickets in `.scratch/vmaas-sim/issues/`):

| Ticket | What |
|---|---|
| 15, 16, 17 | stop/start, delete with capacity release, migrate (the API routes don't exist yet) |
| 18 | bounded retries: give up and mark `FAILED` after N attempts during an outage |
| 19 | drift self-heal: recreate a VM deleted out of band |
| 21 | exponential backoff with jitter in the reconciler (today a failing step retries every tick) |

**Known bugs, open:**

| Ticket | Problem |
|---|---|
| 34 | values that aren't valid UTF-8 are corrupted when the WAL is replayed |
| 35 | a `FAILED` operation is not terminal; the reconciler keeps retrying it |
| 36 | during a leader handoff, the old leader can finish a tick and create a duplicate VM |
| 38 | a closed or failed store answers `500` instead of `503` |
| 39 | after a crash, a revision number can be reused |

## Troubleshooting

| Symptom | Fix |
|---|---|
| docker or kubectl fails with a path like `C:/Program Files/Git/usr/local/bin/...` | Git Bash rewrote a Unix path. `export MSYS_NO_PATHCONV=1` (the Makefile does this for its targets) |
| `bind: address already in use` / `Only one usage of each socket address` | another process (often an old `make forward` or `go run`) holds 8080/8081/8090. Stop it, or set `ADDR=:9080` etc. and point vmcli at it |
| vmctl logs "seed hosts" retries at startup | kv isn't reachable yet. Locally, start kv first; on kind it waits up to 90s (startupProbe) |
| vmctl exits with `LEASE_RENEW must be shorter than LEASE_TTL` | fix those two settings |
| pods stuck in `ImagePullBackOff` on kind | the image wasn't loaded into the nodes: `make load` (or `make redeploy`) |
| code changes don't show up on kind | the image tag is always `dev`, so pods must be restarted: `make redeploy` |
| `make demo` says "refusing to run" | kubectl points at another cluster (e.g. GKE after `gke-up`): `kubectl config use-context kind-vmaas` |
| a VM stays `Pending` | it fits no host (`vmcli hosts` shows free capacity), or no vmctl replica is leader yet |
| `go test -race` fails with "cgo" or "gcc" errors | the race detector needs a C toolchain; run plain `go test ./...` locally and let CI run `-race` |
| fresh local start wanted | stop kv, delete `kv.wal`, `kv.snap`, `kv.wal.*`; restart mockhv |

## Further reading

- [SPEC.md](SPEC.md): the full design, user stories, API contracts and data model
- [PLAN.md](PLAN.md): build order and ticket tables
- [CONTEXT.md](CONTEXT.md): domain vocabulary (acknowledged vs durable write, lease, leader...)
- [docs/adr/0001-apply-before-fsync.md](docs/adr/0001-apply-before-fsync.md) and
  [docs/adr/0002-kv-backed-leader-lease.md](docs/adr/0002-kv-backed-leader-lease.md):
  the two main design decisions and their trade-offs
- [docs/benchmarks.md](docs/benchmarks.md): performance numbers and how they were measured
- [infra/README.md](infra/README.md): GKE setup, costs, Terraform concepts
- [SPEC.v1.md](SPEC.v1.md): an earlier, deeper spec with longer Kubernetes explanations

## License

MIT. See [LICENSE](LICENSE).
