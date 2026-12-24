# 33: `gke-down` leaves no billed disks behind

**What to build:** `make gke-down` first deletes the `vmaas` namespace on the GKE context and waits for it, so the persistent disk behind the kv PVC (which Terraform doesn't manage) is released, then runs `terraform destroy`. It still works if the cluster is already gone or kubectl can't reach it.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] `gke-down` deletes the namespace against the GKE context (never kind), with `--wait` and a timeout, before destroy
- [ ] An unreachable or already-deleted cluster does not stop `terraform destroy` from running
- [ ] `make -n gke-down PROJECT_ID=x TF_STATE_BUCKET=y` shows the ordering
- [ ] infra/README.md notes why the namespace is deleted first

**Concepts:** resources created by controllers (PVC → PD) live outside Terraform state; teardown ordering.

**Mock vs production:** production teams set a StorageClass `reclaimPolicy` deliberately, label disks for cost tracking, and run orphan-disk sweeps; Terraform only knows what it created.
