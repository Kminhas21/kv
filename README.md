# kv: a KV store and VM control plane simulator

A learning project, built as prep for a VM-as-a-Service internship. It is a small
three-service system that mimics how a VM control plane works: a versioned
key-value store (the "etcd"), a hypervisor with injectable faults (the
"vSphere"), and a controller that schedules and reconciles VMs onto it. It runs
on a local `kind` cluster, or on GKE via Terraform.

## The three services

| Service | Port | Plays the role of |
|---|---|---|
| **kv** | 8080 | etcd: HTTP key-value store with per-key versions, `If-Match` compare-and-swap, a JSON-lines WAL with replay, group-commit fsync (`WAL_FSYNC=off\|batch\|always`), key TTLs, snapshots and WAL segment compaction |
| **mockhv** | 8081 | vCenter / libvirt: fake hypervisor with async tasks and fault switches (outage, failure rate, create delay, lost responses) |
| **vmctl** | 8090 | the control plane: VM REST API, first-fit scheduler and reconciler. Runs 3 replicas; a kv-backed leader lease ([ADR-0002](docs/adr/0002-kv-backed-leader-lease.md)) picks the one that reconciles |

Tools: `cmd/vmcli` (manual-testing CLI) and `cmd/kvbench` (kv load generator).

```
 vmcli / curl
      |
      v
 +---------+  state (CAS)  +------+          +--------+
 | vmctl x3| <-----------> |  kv  | -> WAL ->| disk   |
 | (leader | provider API  +------+          +--------+
 |  recon.)| ------------> +--------+
 +---------+               | mockhv |  fake VMs, tasks, faults
                           +--------+
```

vmctl keeps no state of its own: every VM, operation and host record lives in
kv, so a killed vmctl pod resumes from kv and never creates a duplicate VM.

## Quick start

Prerequisites: Go 1.26, Docker, kind, kubectl, GNU make, and Git Bash on Windows.

```sh
go test ./...        # unit tests plus the in-process system harness (no cluster needed)
make up              # kind cluster + image + deploy, waits until Ready
make forward         # port-forwards kv/mockhv/vmctl (+ Grafana :3000, Prometheus :9090); Ctrl+C to stop
make demo            # guided end-to-end walkthrough with self-checks (DEMO_AUTO=1 make demo to skip pauses)
make kind-down       # tear the cluster down
```

With `make forward` running in another terminal:

```sh
go run ./cmd/vmcli vm create -name web -cpu 2 -mem 1024
go run ./cmd/vmcli vm watch <vm-id>
go run ./cmd/vmcli hosts
go run ./cmd/vmcli hv faults -outage=true     # break the hypervisor on purpose
go run ./cmd/vmcli kv list vms/               # see the raw records
```

Run `go run ./cmd/vmcli` with no arguments for the full command list. Other targets:
`make redeploy`, `make status`, `make logs`, `make bench`, `make test` (vet + test).
GKE deployment (costs money) is described in [infra/README.md](infra/README.md).

## Documentation

- [SPEC.md](SPEC.md): the design and API contracts
- [PLAN.md](PLAN.md): build order and ticket tables; tickets live in `.scratch/vmaas-sim/issues/`
- [docs/adr/](docs/adr/): architecture decisions (apply-before-fsync, kv-backed leader lease)
- [docs/benchmarks.md](docs/benchmarks.md): measured numbers. Honest summary: the 14K writes/s target is met, but the p99 < 1ms target is **not** met (about 3.8ms), and the numbers were taken with a kind cluster running, so a re-run on an idle machine is pending
- [CONTEXT.md](CONTEXT.md): domain vocabulary

## Status

Built: kv (durability, TTL, snapshots, CAS), mockhv, vmctl create path with
idempotency keys, scheduling, provisioning and reconciliation, graceful
shutdown, leader lease, Prometheus metrics and Grafana (kind), Terraform/GKE,
CI (`go vet`, `go test -race`, benchmarks smoke run).

Open: VM lifecycle operations (stop/start, delete, migrate, tickets 15-17),
provider outage handling and max attempts (18), drift self-heal (19), and
hardening tickets 34, 35, 36, 38, 39. See `.scratch/vmaas-sim/issues/`.
