# Vigil

> **Is your system ready to ship?** Vigil answers that question.

Vigil is a Kubernetes-native fault injection engine built around a single idea stolen from Riot Games: **confidence is not binary**. Don't ask "did it survive the fault?" Ask "has it survived the fault 100 times in a row?"

Most chaos engineering tools tell you what broke. Vigil tells you when you're ready.

---

## The Problem

Chaos Mesh, Litmus, and similar tools inject faults. That's table stakes. What they don't do:

- Track consecutive success streaks toward a confidence threshold
- Block a launch until all goals are met
- Stay silent when things are fine and only alert when a human is needed
- Give you a single score: *"87/100 — NOT READY"*

Vigil does all of this, inspired by how Riot Games validated their Redis-on-Kubernetes infrastructure before launch.

---

## How It Works

You define **2 YAML files**. Vigil generates the report.

### 1. Define what to break — `FaultSpec`

```yaml
apiVersion: vigil.io/v1alpha1
kind: FaultSpec
metadata:
  name: kill-random-redis-pod
spec:
  type: pod-kill
  description: "Kill a random Redis pod to test cluster recovery"
  target:
    namespace: payments
    labelSelector:
      app: redis
    delta: 1
```

### 2. Define how confident you need to be — `ConfidenceGoal`

```yaml
apiVersion: vigil.io/v1alpha1
kind: ConfidenceGoal
metadata:
  name: redis-resilience
spec:
  faultRef: kill-random-redis-pod
  schedule: "30 * * * *"       # run every hour at :30
  successThreshold: 100         # must pass 100 times in a row
  environment: production
  hypothesis: "When a Redis pod is killed, the cluster elects a new primary within 30s and no API errors are surfaced to clients"
  notify:
    onlyOnFailure: true          # silence is golden — only alert when human needed
    slack: "#sre-alerts"
```

### 3. Check your readiness score

```bash
$ kubectl get readinessreport payments-service

NAME               SERVICE    SCORE   VERDICT       PASSED   TOTAL
payments-service   payments   87      IN_PROGRESS   1        2
```

```bash
$ vigil report payments-service

payments-service — Score: 87/100 — IN_PROGRESS

  ✅ network-partition    ██████████  100/100  PASSED
  🔄 redis-resilience     ████████░░   87/100  streak: 87

  2 goals · 1 passed · estimated ready in ~13 runs
```

The `ReadinessReport` is **never written by you** — Vigil generates and updates it automatically as ConfidenceGoals accumulate streaks.

---

## Core Concepts

### Confidence Streak
The number of **consecutive** successful fault injections. A single failure resets the streak to zero. This forces your system to prove sustained resilience, not just occasional survival.

### Hypothesis-First
Every `ConfidenceGoal` requires a `hypothesis` field. Writing down what you expect to happen before running is a discipline, not optional. It forces you to think through the failure mode in advance — when you're calm, not at 3am during an incident.

### Smart Notifications
Vigil defaults to `onlyOnFailure: true`. 100 tests a day means 100 Slack messages nobody reads. Vigil stays silent when your system is healthy and only pages you when a human decision is needed.

### Environment Gating
Goals are scoped to `qa`, `staging`, or `production`. Destructive tests stay in QA. Production runs only what you're confident won't cause an outage.

---

## Architecture

Vigil is a Kubernetes Operator with 3 CRDs:

```
FaultSpec          →  what to inject (reusable template)
ConfidenceGoal     →  when to inject + how many times must pass
ReadinessReport    →  auto-generated score and verdict (never written by users)
```

The controller reconciliation loop:
1. `ConfidenceGoalReconciler` watches for scheduled runs, executes via the fault engine, updates streak
2. `ReadinessReportReconciler` watches ConfidenceGoal changes, recalculates score and verdict
3. Notifier fires only when streak resets to zero (failure) or goal reaches threshold (passed)

---

## Getting Started

### Prerequisites
- Kubernetes 1.25+
- Go 1.22+ (for development)

### Install

```bash
kubectl apply -f https://github.com/vigil-io/vigil/releases/latest/download/install.yaml
```

### Quick Start

```bash
# Clone the repo
git clone https://github.com/vigil-io/vigil
cd vigil

# Apply the example
kubectl apply -f docs/examples/redis-resilience/

# Watch the report
kubectl get readinessreport -w
```

---

## Project Structure

```
vigil/
├── api/v1alpha1/
│   ├── faultspec_types.go          # FaultSpec CRD schema
│   ├── confidencegoal_types.go     # ConfidenceGoal CRD schema
│   ├── readinessreport_types.go    # ReadinessReport CRD schema
│   └── groupversion_info.go
├── cmd/vigil/
│   └── main.go                     # Operator entrypoint
├── internal/
│   ├── controller/                 # Reconciliation loops
│   ├── engine/
│   │   └── executor.go             # Fault injection engine (K8s API)
│   └── scorer/
│       └── scorer.go               # Confidence scoring logic
├── config/
│   ├── crd/                        # Generated CRD manifests
│   └── rbac/                       # RBAC for the operator
└── docs/
    └── examples/                   # Example FaultSpecs and ConfidenceGoals
```

---

## Supported Fault Types

| Type | Status | Description |
|------|--------|-------------|
| `pod-kill` | ✅ Ready | Delete random pods matching selector |
| `pod-failure` | 🔄 Planned | Set invalid image to simulate crash loop |
| `cpu-stress` | 🔄 Planned | Inject CPU pressure via ephemeral container |
| `memory-stress` | 🔄 Planned | Inject memory pressure via ephemeral container |
| `network-partition` | 🔄 Planned | Inject network policy to simulate partition |

---

## Inspired By

This project is a direct open-source implementation of the fault injection philosophy described by Doug Lardo in the [Riot Games technical blog on Fault Injection Testing](https://technology.riotgames.com/news/fixing-internet-real-time-applications-riot).

Key ideas taken from Riot's journey:
- "Pass the test 100 times in a row" as a confidence bar
- Automate everything — human variables are the biggest source of noise
- FIT tests are pass/fail agnostic — your monitoring is the source of truth
- Run tests in production. If you're scared to, you have more work to do
- Only notify when a human is needed — not on every run

---

## Contributing

Vigil is in early development. The best way to contribute right now:

1. Try the `pod-kill` fault type on a real cluster
2. File issues for fault types you need
3. Implement a new fault type in `internal/engine/executor.go`

See [CONTRIBUTING.md](CONTRIBUTING.md) for details.

---

## License

Apache 2.0
