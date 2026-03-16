# K8s CrashLoop Auto Remediator

A production-grade Kubernetes controller written in Go that automatically detects and remediates `CrashLoopBackOff` pods — with rate-limiting, cooldown windows, a dead-letter queue, and Prometheus metrics.

## Problem

In a production Kubernetes cluster, pods stuck in `CrashLoopBackOff` require manual intervention or custom alerting pipelines. At scale, this creates operational toil and increases MTTR. This controller automates safe remediation with configurable guardrails.

## Architecture

```
┌──────────────────────────────────────────────────────────┐
│                    Kubernetes API Server                  │
└──────────────┬──────────────────────────┬────────────────┘
               │ Watch (pod events)        │ Delete (remediate)
               ▼                           │
┌──────────────────────────┐               │
│     Controller Loop       │───────────────┘
│                           │
│  1. Detect CrashLoopBackOff
│  2. Check cooldown window  │
│  3. Check max restarts     │
│  4. Delete pod → kubelet   │
│     recreates from RS/DS   │
│  5. Record to DLQ if limit │
│     exceeded               │
└──────────┬────────────────┘
           │ metrics
           ▼
┌──────────────────────┐
│  /metrics (Prometheus)│    crashloop_remediations_total
│  /healthz             │    crashloop_dlq_total
└──────────────────────┘    crashloop_errors_total
```

## Features

- **Auto-remediation** — detects `CrashLoopBackOff` via the Kubernetes Watch API and deletes the pod, triggering recreation by the owning ReplicaSet/DaemonSet
- **Rate-limiting with cooldown** — configurable cooldown window prevents hammering a repeatedly failing pod
- **Dead-letter queue** — pods exceeding `--max-restarts` are abandoned and counted separately, preventing infinite restart loops
- **Graceful shutdown** — handles `SIGTERM`/`SIGINT`, finishes in-flight work before exiting
- **Prometheus metrics** — exposes `remediations_total`, `dlq_total`, `errors_total` at `/metrics`
- **In-cluster and local modes** — runs in-cluster via ServiceAccount or locally via `--kubeconfig`

## Quick Start

### Local (with minikube)

```bash
# Start a local cluster
minikube start

# Run the controller locally (uses ~/.kube/config)
go run ./main.go --kubeconfig=$HOME/.kube/config --cooldown=30s --max-restarts=3

# In another terminal — deploy a crashing pod
kubectl run crash-test --image=busybox -- /bin/sh -c "exit 1"

# Watch the controller remediate it
kubectl get pods -w
```

### In-Cluster (Kubernetes deployment)

```bash
# Apply RBAC
kubectl apply -f deploy/rbac.yaml

# Deploy the controller
kubectl apply -f deploy/deployment.yaml

# Verify
kubectl get pods -l app=crashloop-remediator
kubectl logs -l app=crashloop-remediator -f
```

## Configuration

| Flag | Default | Description |
|---|---|---|
| `--kubeconfig` | `$KUBECONFIG` | Path to kubeconfig (omit for in-cluster) |
| `--namespace` | `""` (all) | Namespace to watch |
| `--max-restarts` | `3` | Max auto-restarts before DLQ |
| `--cooldown` | `2m` | Cooldown between restarts for same pod |
| `--metrics-addr` | `:8080` | Address for `/metrics` and `/healthz` |

## Metrics

| Metric | Type | Description |
|---|---|---|
| `crashloop_remediations_total` | Counter | Pods successfully remediated |
| `crashloop_dlq_total` | Counter | Pods abandoned (exceeded max restarts) |
| `crashloop_errors_total` | Counter | Failed pod deletions |

Scrape with Prometheus or view raw at `http://localhost:8080/metrics`.

## Running Tests

```bash
CGO_ENABLED=0 go test ./... -v
```

Tests cover:
- CrashLoopBackOff pod is deleted (remediated)
- Healthy pod is untouched
- Cooldown window prevents double-remediation
- Max restarts triggers DLQ behavior

## Project Structure

```
.
├── main.go                    # Entry point — flags, k8s client, HTTP server, graceful shutdown
├── controller/
│   ├── remediator.go          # Core watch loop, reconcile logic, cooldown, DLQ
│   └── remediator_test.go     # Unit tests using fake k8s client
├── metrics/
│   └── metrics.go             # Prometheus registry and counter definitions
├── deploy/
│   ├── rbac.yaml              # ServiceAccount, ClusterRole, ClusterRoleBinding
│   └── deployment.yaml        # Deployment + Service with liveness/readiness probes
└── Dockerfile                 # Multi-stage build — scratch final image
```

## Design Decisions

- **Watch API over polling** — uses `client-go` Watch (long-poll) rather than periodic List to minimize API server load and get near-instant event delivery
- **In-memory state** — pod remediation state is stored in-memory intentionally; the controller is stateless across restarts and re-detects pods on startup
- **Delete over restart** — deleting the pod forces kubelet to pull a fresh image and recreate from the owning controller (ReplicaSet/DaemonSet), which is safer than using the exec restart mechanism
- **Fake client for tests** — uses `k8s.io/client-go/kubernetes/fake` for unit tests with zero cluster dependency
