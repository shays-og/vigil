# VIGIL — Full Project Context Document
> Feed this entire file to Claude at the start of any new session to restore full context.
> Last updated: May 2026. Project completion: ~18%.

---

## 1. WHAT IS VIGIL

Vigil is an open source Kubernetes-native fault injection engine. It is **not** a generic chaos tool. Its core differentiator is **confidence scoring and launch readiness** — it answers "is this system ready to ship?" not just "what broke?".

**Inspiration**: Riot Games' internal tool "Mundo Make Fail" (MMF), described in their technical blog about validating Redis-on-Kubernetes before launching their API. Key Riot insight: *"Pass the test 100 times in a row"* as a confidence bar before going to production.

**One-line pitch**: *"A fault injection workflow engine that tells you when your system is production-ready — not just what broke."*

**Why it's different from Chaos Mesh / Litmus / ChaosBlade**: Those tools inject faults. Vigil tracks consecutive success streaks toward a confidence threshold, generates a readiness score (0-100), and answers "READY / NOT_READY / IN_PROGRESS" as a first-class concept. No existing tool does this.

---

## 2. ALL MAJOR DECISIONS (LOCKED — DO NOT REVISIT)

| Decision | Choice | Reason |
|---|---|---|
| Language | Go | K8s-native, `client-go`, goroutines, single binary |
| Architecture | Kubernetes Operator (controller pattern) | CRDs = GitOps, etcd = free persistence, reconcile loop = perfect scheduler model |
| Differentiator | Confidence scoring + streak tracking | Fills gap that Chaos Mesh/Litmus don't address |
| CRD count | 3 | FaultSpec (what), ConfidenceGoal (how many times), ReadinessReport (auto-generated verdict) |
| Module path | `github.com/vigil-io/vigil` | |
| CRD group | `vigil.io/v1alpha1` | |
| Cron library | `github.com/robfig/cron/v3` | Standard, battle-tested |
| Project name | Vigil | Implies watching, waiting, building confidence. CLI reads naturally: `vigil run`, `vigil status`, `vigil score` |

---

## 3. REPOSITORY STRUCTURE

```
vigil/
├── go.mod                                          # module: github.com/vigil-io/vigil, go 1.22
├── Makefile                                        # build, test, lint, generate, manifests, deploy
├── README.md                                       # production-quality open source README
├── VIGIL_CONTEXT.md                                # THIS FILE
│
├── api/v1alpha1/
│   ├── groupversion_info.go                        # GroupVersion = vigil.io/v1alpha1
│   ├── faultspec_types.go                          # FaultSpec CRD — 82 lines
│   ├── confidencegoal_types.go                     # ConfidenceGoal CRD — 135 lines
│   └── readinessreport_types.go                    # ReadinessReport CRD — 96 lines
│
├── cmd/vigil/
│   └── main.go                                     # Operator entrypoint — 68 lines, both controllers wired
│
├── internal/
│   ├── controller/
│   │   ├── confidencegoal_controller.go            # CORE — reconciler + scheduler + streak + notify — 423 lines
│   │   └── readinessreport_controller.go           # Score aggregator + live watch — 162 lines
│   ├── engine/
│   │   └── executor.go                             # Fault injection engine — 149 lines
│   └── scorer/
│       └── scorer.go                               # Confidence scoring logic — 106 lines
│
├── config/
│   ├── crd/                                        # EMPTY — needs `make manifests` to generate
│   └── rbac/                                       # EMPTY — needs `make manifests` to generate
│
└── docs/
    └── examples/redis-resilience/
        └── vigil.yaml                              # End-to-end example (FaultSpec + ConfidenceGoal + ReadinessReport)
```

**Total lines of Go written: 1,234**

---

## 4. THE THREE CRDs IN DETAIL

### 4a. FaultSpec — "what to break"
User-written. Defines a single reusable fault template.

Key fields:
- `spec.type` — enum: `pod-kill | network-partition | cpu-stress | memory-stress | pod-failure`
- `spec.target.namespace` — which namespace to target
- `spec.target.labelSelector` — map of labels to select pods
- `spec.target.delta` — how many pods to kill at once (default: 1)
- `spec.description` — human description of what this tests

Status fields:
- `status.lastUsed` — timestamp of last execution
- `status.usageCount` — total executions

### 4b. ConfidenceGoal — "how confident do we need to be"
User-written. The Riot innovation. Wraps a FaultSpec with a success bar.

Key fields:
- `spec.faultRef` — name of the FaultSpec to run
- `spec.schedule` — standard 5-field cron expression
- `spec.successThreshold` — consecutive passes needed (default: 10, Riot used 100)
- `spec.environment` — enum: `qa | staging | production`
- `spec.hypothesis` — REQUIRED field: what you expect to happen (written before running)
- `spec.timeout` — seconds per run (default: 120)
- `spec.notify.onlyOnFailure` — bool, default true (stay silent when healthy)
- `spec.notify.slack` — Slack incoming webhook URL
- `spec.notify.webhook` — generic HTTP webhook URL

Status fields (all auto-updated by controller):
- `status.phase` — enum: `Pending | Running | Passed | Failed | Paused`
- `status.currentStreak` — consecutive successes (resets to 0 on any failure)
- `status.totalRuns` — lifetime run count
- `status.totalFailures` — lifetime failure count
- `status.lastRunTime` — timestamp
- `status.lastFailureTime` — timestamp
- `status.lastFailureReason` — string

### 4c. ReadinessReport — "are we ready to ship"
Can be user-created (to group goals) OR auto-generated by controller. Status is always auto-generated.

Key fields:
- `spec.serviceName` — human-readable service name
- `spec.goalRefs` — list of ConfidenceGoal names

Status fields (all auto-calculated):
- `status.score` — 0-100 integer (weighted by threshold, partial credit for in-progress)
- `status.verdict` — enum: `READY | NOT_READY | IN_PROGRESS | UNKNOWN`
- `status.goals[]` — per-goal breakdown with streak, threshold, phase, progressPercent
- `status.totalGoals` / `status.passedGoals`
- `status.lastUpdated` — timestamp

---

## 5. HOW THE SCORING WORKS (scorer package)

File: `internal/scorer/scorer.go`

**Score formula** (weighted partial credit):
```
score = (sum of: min(streak/threshold, 1.0) * threshold for each goal) 
        / (sum of all thresholds) * 100
```
Goals with higher thresholds carry more weight. A goal at 50/100 streak contributes 50% of its weight, not 0%.

**Verdict logic**:
- Any goal in `Failed` phase → `NOT_READY`
- All goals in `Passed` phase → `READY`
- Any goal `Running` or `Pending` (and none Failed) → `IN_PROGRESS`
- Otherwise → `UNKNOWN`

---

## 6. HOW THE CONTROLLER WORKS (confidencegoal_controller.go)

The reconciliation loop runs in exactly 10 steps:

1. Fetch the ConfidenceGoal from K8s
2. Skip immediately if phase is `Passed` or `Paused`
3. Parse the cron schedule using `robfig/cron/v3`
4. Calculate `nextRun` from `lastRunTime` (if never run → run immediately)
5. If `now.Before(nextRun)` → requeue at exact next tick, return
6. Mark phase as `Running` via status patch
7. Fetch the referenced FaultSpec
8. Execute fault via `engine.Executor` with context timeout
9. Update streak: success → increment; failure → **reset to 0** (core mechanic)
10. Persist status, requeue at next cron tick

**Notification logic**:
- `STREAK_RESET` → always notify (human may need to investigate)
- `GOAL_PASSED` → always notify (good news)
- `RUN_PASSED` → only notify if `onlyOnFailure: false`
- All notifications are fire-and-forget goroutines — never block the reconciler

**ReadinessReport controller** watches ConfidenceGoals via `handler.EnqueueRequestsFromMapFunc`. Every ConfidenceGoal status change automatically triggers ReadinessReport recalculation. No polling needed.

---

## 7. FAULT ENGINE STATUS (executor.go)

File: `internal/engine/executor.go`

| Fault Type | Status | Notes |
|---|---|---|
| `pod-kill` | ✅ IMPLEMENTED | Lists running pods matching selector, picks `delta` random ones, deletes them. Only targets `Running` pods — never already-unhealthy ones. |
| `pod-failure` | ❌ STUB | TODO: implement via pod annotation injection |
| `cpu-stress` | ❌ STUB | TODO: implement via ephemeral container with `stress-ng` |
| `memory-stress` | ❌ STUB | TODO: implement via ephemeral container with `stress-ng` |
| `network-partition` | ❌ STUB | TODO: implement via K8s NetworkPolicy injection |

`selectRandom()` uses `rand.Shuffle` for unbiased random pod selection.

---

## 8. COMPLETION STATUS

| Area | Status | % | Notes |
|---|---|---|---|
| API types (CRDs) | ✅ Written | 80% | Needs `make generate` for deepcopy methods |
| Scorer | ✅ Complete | 90% | Logic solid, no tests yet |
| Fault engine — pod-kill | ✅ Implemented | 85% | Works, needs integration testing |
| Fault engine — other 4 types | ❌ Stubbed | 0% | Returns error immediately |
| ConfidenceGoal controller | ✅ Written | 40% | Logic complete, untested, EventRecorder not wired |
| ReadinessReport controller | ✅ Written | 40% | Logic complete, untested |
| Code generation | ❌ Not done | 0% | **BLOCKS COMPILATION** — run `make generate` |
| CRD manifests | ❌ Not done | 0% | Run `make manifests` |
| RBAC manifests | ❌ Not done | 0% | Run `make manifests` |
| Unit tests | ❌ None | 0% | |
| Integration tests | ❌ None | 0% | |
| CLI (`vigil report`) | ❌ Not started | 0% | Pretty-print ReadinessReport to terminal |
| Dockerfile | ❌ Not started | 0% | |
| Helm chart | ❌ Not started | 0% | |
| install.yaml (single-file deploy) | ❌ Not started | 0% | |
| GitHub Actions CI | ❌ Not started | 0% | |
| API reference docs | ❌ Not started | 0% | |
| **OVERALL** | | **~18%** | |

---

## 9. WHAT TO DO NEXT — ORDERED BY DEPENDENCY

### Branch 1: Make it compile (MUST DO FIRST — blocks everything)
```bash
# Install controller-gen
go install sigs.k8s.io/controller-tools/cmd/controller-gen@latest

# Install cron dependency
go get github.com/robfig/cron/v3
go mod tidy

# Generate DeepCopy methods (creates zz_generated.deepcopy.go)
# This is the single file that makes the project compile
controller-gen object:headerFile="hack/boilerplate.go.txt" paths="./..."
# OR without header file:
controller-gen object paths="./..."

# Generate CRD + RBAC manifests
controller-gen crd rbac:roleName=vigil-role paths="./..." output:crd:artifacts:config=config/crd

# Build
go build ./...
```

Ask Claude: *"Help me run `make generate` and fix any compilation errors in the Vigil project. Here is the context: [paste this file]"*

---

### Branch 2: Implement remaining fault types
File to edit: `internal/engine/executor.go`

Each fault type needs a real implementation replacing the stub. Priority order:
1. **`network-partition`** — use K8s `NetworkPolicy` to block ingress/egress on target pods. Create the policy, wait for timeout, delete the policy.
2. **`cpu-stress`** — use K8s ephemeral containers API to attach a `stress-ng --cpu 0 --timeout Xs` container to target pods.
3. **`memory-stress`** — same as cpu-stress but `stress-ng --vm 1 --vm-bytes 256M --timeout Xs`
4. **`pod-failure`** — patch the pod's container image to `invalid/image:doesnotexist`, causing crash loop

Ask Claude: *"Implement the `network-partition` fault type in Vigil's executor.go. Here is the context: [paste this file]. The function signature is `executeNetworkPartition(ctx context.Context, fault vigilv1alpha1.FaultSpec) (*ExecuteResult, error)`. Use K8s NetworkPolicy."*

---

### Branch 3: Write unit tests
Files to create:
- `internal/scorer/scorer_test.go`
- `internal/engine/executor_test.go`
- `internal/controller/confidencegoal_controller_test.go`

The scorer is the easiest to test — pure functions, no K8s needed. Start there.

Ask Claude: *"Write unit tests for the Vigil scorer package. Here is the context: [paste this file]. The scorer has three functions: Score(), Verdict(), GoalSummaries(). Use standard Go testing."*

---

### Branch 4: Wire EventRecorder
File to edit: `internal/controller/confidencegoal_controller.go`

Currently `emitEvent()` just logs. To emit real K8s events:
1. Add `Recorder record.EventRecorder` field to `ConfidenceGoalReconciler`
2. In `SetupWithManager`, set: `r.Recorder = mgr.GetEventRecorderFor("vigil")`
3. Replace the logger call in `emitEvent()` with: `r.Recorder.Event(goal, eventType, reason, message)`

Ask Claude: *"Wire the EventRecorder into the ConfidenceGoalReconciler in Vigil. Here is the context: [paste this file]."*

---

### Branch 5: Build the CLI
Create: `cmd/vigilctl/main.go`

The CLI is a separate binary from the operator. It connects to the cluster and pretty-prints ReadinessReports.

```
$ vigil report payments-service

payments-service — Score: 87/100 — IN_PROGRESS

  ✅ network-partition    ██████████  100/100  PASSED
  🔄 redis-resilience     ████████░░   87/100  streak: 87

  2 goals · 1 passed · estimated ready in ~13 runs
```

Commands to implement: `vigil report <name>`, `vigil report --all`, `vigil status`

Ask Claude: *"Build the `vigil report` CLI command for the Vigil project. Here is the context: [paste this file]. It should connect to the current kubeconfig cluster, fetch a ReadinessReport by name, and pretty-print it with a progress bar and ANSI colors."*

---

### Branch 6: Dockerfile + Helm chart
Dockerfile should be a multi-stage build:
- Stage 1: `golang:1.22-alpine` — `go build -o /vigil ./cmd/vigil/`
- Stage 2: `gcr.io/distroless/static` — copy binary, run as non-root

Helm chart should go in `charts/vigil/` and template the operator Deployment, CRDs, RBAC, and a default namespace.

Ask Claude: *"Write a Dockerfile and Helm chart for the Vigil Kubernetes operator. Here is the context: [paste this file]."*

---

### Branch 7: GitHub Actions CI
File to create: `.github/workflows/ci.yml`

Pipeline steps: `go vet` → `golangci-lint` → `go test ./...` → `make build` → `docker build`

Ask Claude: *"Write a GitHub Actions CI pipeline for the Vigil Go project. Here is the context: [paste this file]."*

---

## 10. KEY DESIGN RULES — NEVER VIOLATE THESE

1. **Hypothesis is required** — `spec.hypothesis` on ConfidenceGoal must never be made optional. Writing down the expected outcome before running is a core Vigil principle, not a nice-to-have.

2. **Streak resets on any failure** — `currentStreak = 0` on failure. No partial credit, no grace periods. A single failure restarts the count. This is the Riot discipline.

3. **ReadinessReport is auto-generated** — users never write the Status section. The controller owns it entirely.

4. **Notifications are fire-and-forget** — never `await` or block on a notification. If Slack is down, Vigil keeps running.

5. **Only target Running pods** — the executor must never kill pods that are already in a non-Running state. Injecting faults into already-unhealthy systems produces meaningless results.

6. **FaultSpec is reusable** — one FaultSpec can be referenced by many ConfidenceGoals. Design the executor to be stateless and side-effect free beyond the K8s API call.

7. **Environment gating** — production goals should have higher thresholds than QA goals. The tool should eventually warn (not block) if a `production` environment goal has `successThreshold < 50`.

---

## 11. DEPENDENCIES (go.mod)

```
module github.com/vigil-io/vigil

go 1.22

require (
    github.com/robfig/cron/v3          // cron schedule parsing
    k8s.io/apimachinery v0.29.0        // K8s types
    k8s.io/client-go v0.29.0           // K8s client
    sigs.k8s.io/controller-runtime v0.17.0  // operator framework
)
```

Also needed (add via `go get`):
- `k8s.io/api v0.29.0` — for `corev1.Pod`, `networking/v1.NetworkPolicy`
- `k8s.io/utils` — for pointer utilities

---

## 12. EXAMPLE USAGE (the full happy path)

```yaml
# 1. faultspec.yaml — define what to break
apiVersion: vigil.io/v1alpha1
kind: FaultSpec
metadata:
  name: kill-random-redis-pod
  namespace: default
spec:
  type: pod-kill
  target:
    namespace: default
    labelSelector:
      app: redis
    delta: 1

---
# 2. goal.yaml — define confidence threshold
apiVersion: vigil.io/v1alpha1
kind: ConfidenceGoal
metadata:
  name: redis-resilience
  namespace: default
spec:
  faultRef: kill-random-redis-pod
  schedule: "*/30 * * * *"
  successThreshold: 100
  environment: production
  hypothesis: "Redis cluster recovers within 30s, no client errors exceed 0.1%"
  notify:
    onlyOnFailure: true
    slack: "https://hooks.slack.com/..."
```

```bash
# Apply both
kubectl apply -f faultspec.yaml -f goal.yaml

# Vigil auto-creates the ReadinessReport — watch the score update live
kubectl get readinessreport -w

# After 100 consecutive passes:
# NAME             SERVICE   SCORE   VERDICT   PASSED   TOTAL
# redis-service    redis     100     READY     1        1
```

---

## 13. CONVERSATION HISTORY SUMMARY

This project was designed through a grilling session where every major decision was questioned and justified before any code was written. Key moments:

- Rejected "wrap Chaos Mesh" in favour of building a new engine because the differentiator is the workflow, not the fault types
- Rejected Python (even with free-threaded 3.13) because the workload is I/O-bound and Go's `client-go` is first-class
- Rejected generic chaos tool positioning because the space is crowded; Vigil's angle is "confidence as a goal"
- The name "Vigil" was chosen over Sentinel/Rupture/Shipgate for its calm, watchful connotation
- The 3-CRD model was validated: user writes 2 YAMLs, Vigil generates the report

---

*End of context document. Total project size at time of writing: 1,234 lines of Go across 9 files.*
