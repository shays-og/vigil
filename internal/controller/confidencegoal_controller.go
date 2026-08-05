// Package controller implements the Vigil Kubernetes controllers.
package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/robfig/cron/v3"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	vigilv1alpha1 "github.com/vigil-io/vigil/api/v1alpha1"
	"github.com/vigil-io/vigil/internal/engine"
)

// ConfidenceGoalReconciler reconciles ConfidenceGoal objects.
//
// The reconciliation loop is the scheduler. It runs on every change to a
// ConfidenceGoal and also re-queues itself at the next cron tick. This means:
//   - On spec change → immediate reconcile to pick up new schedule/threshold
//   - On schedule tick → execute fault, update streak, re-queue for next tick
//   - On streak reaching threshold → mark PASSED, stop re-queuing
//
// +kubebuilder:rbac:groups=vigil.io,resources=confidencegoals,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=vigil.io,resources=confidencegoals/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=vigil.io,resources=confidencegoals/finalizers,verbs=update
// +kubebuilder:rbac:groups=vigil.io,resources=faultspecs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
type ConfidenceGoalReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Executor *engine.Executor
}

// NewConfidenceGoalReconciler constructs a reconciler with all dependencies wired
func NewConfidenceGoalReconciler(c client.Client, s *runtime.Scheme) *ConfidenceGoalReconciler {
	return &ConfidenceGoalReconciler{
		Client:   c,
		Scheme:   s,
		Executor: engine.NewExecutor(c),
	}
}

// SetupWithManager registers the reconciler with the controller-runtime manager
func (r *ConfidenceGoalReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&vigilv1alpha1.ConfidenceGoal{}).
		Complete(r)
}

// Reconcile is the main reconciliation loop. Called by controller-runtime whenever
// a ConfidenceGoal is created, updated, or re-queued by a previous reconcile.
func (r *ConfidenceGoalReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("confidencegoal", req.NamespacedName)

	// --- 1. Fetch the ConfidenceGoal ---
	goal := &vigilv1alpha1.ConfidenceGoal{}
	if err := r.Get(ctx, req.NamespacedName, goal); err != nil {
		if errors.IsNotFound(err) {
			// Deleted — nothing to do
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get ConfidenceGoal: %w", err)
	}

	// --- 2. Skip if already PASSED or PAUSED ---
	if goal.Status.Phase == vigilv1alpha1.GoalPhasePassed {
		logger.Info("goal already PASSED, no further runs needed")
		return ctrl.Result{}, nil
	}
	if goal.Status.Phase == vigilv1alpha1.GoalPhasePaused {
		logger.Info("goal is PAUSED, skipping")
		return ctrl.Result{}, nil
	}

	// --- 3. Parse the cron schedule ---
	schedule, err := parseCron(goal.Spec.Schedule)
	if err != nil {
		logger.Error(err, "invalid cron schedule", "schedule", goal.Spec.Schedule)
		return r.markFailed(ctx, goal, fmt.Sprintf("invalid cron schedule: %v", err))
	}

	// --- 4. Decide if it's time to run ---
	now := time.Now().UTC()
	nextRun := nextScheduledTime(schedule, goal.Status.LastRunTime, now)

	if now.Before(nextRun) {
		// Not time yet — re-queue exactly at the next scheduled tick
		requeueAfter := nextRun.Sub(now)
		logger.Info("not yet time to run", "nextRun", nextRun, "requeueAfter", requeueAfter)
		return ctrl.Result{RequeueAfter: requeueAfter}, nil
	}

	// --- 5. Mark as Running ---
	if err := r.setPhase(ctx, goal, vigilv1alpha1.GoalPhaseRunning); err != nil {
		return ctrl.Result{}, err
	}
	logger.Info("executing fault injection", "faultRef", goal.Spec.FaultRef, "streak", goal.Status.CurrentStreak)

	// --- 6. Fetch the referenced FaultSpec ---
	fault := &vigilv1alpha1.FaultSpec{}
	faultKey := types.NamespacedName{Name: goal.Spec.FaultRef, Namespace: req.Namespace}
	if err := r.Get(ctx, faultKey, fault); err != nil {
		if errors.IsNotFound(err) {
			return r.markFailed(ctx, goal, fmt.Sprintf("FaultSpec %q not found", goal.Spec.FaultRef))
		}
		return ctrl.Result{}, fmt.Errorf("failed to get FaultSpec: %w", err)
	}

	// --- 7. Execute the fault with a timeout ---
	timeout := time.Duration(goal.Spec.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	result, execErr := r.Executor.Execute(execCtx, *fault)

	// --- 8. Update streak based on result ---
	now = time.Now().UTC()
	nowMeta := metav1.NewTime(now)

	// Re-fetch to get latest resource version before patching status
	if err := r.Get(ctx, req.NamespacedName, goal); err != nil {
		return ctrl.Result{}, err
	}

	goal.Status.TotalRuns++
	goal.Status.LastRunTime = &nowMeta

	if execErr != nil || (result != nil && !result.Success) {
		// --- FAILURE path ---
		failureReason := ""
		if execErr != nil {
			failureReason = execErr.Error()
		} else {
			failureReason = result.FailureReason
		}

		streakBefore := goal.Status.CurrentStreak
		goal.Status.CurrentStreak = 0 // reset the streak — this is the core mechanic
		goal.Status.TotalFailures++
		goal.Status.LastFailureTime = &nowMeta
		goal.Status.LastFailureReason = failureReason
		goal.Status.Phase = vigilv1alpha1.GoalPhaseRunning

		logger.Info("fault injection FAILED — streak reset",
			"streakBefore", streakBefore,
			"reason", failureReason,
		)

		// Notify on failure (always — this is when human intervention may be needed)
		r.notify(ctx, goal, notifyPayload{
			GoalName:      goal.Name,
			Event:         "STREAK_RESET",
			StreakBefore:  streakBefore,
			StreakAfter:   0,
			Threshold:     goal.Spec.SuccessThreshold,
			FailureReason: failureReason,
			Environment:   string(goal.Spec.Environment),
		})

		r.emitEvent(ctx, goal, corev1.EventTypeWarning, "StreakReset",
			fmt.Sprintf("streak reset to 0 after %d consecutive passes: %s", streakBefore, failureReason))

	} else {
		// --- SUCCESS path ---
		goal.Status.CurrentStreak++

		logger.Info("fault injection PASSED",
			"streak", goal.Status.CurrentStreak,
			"threshold", goal.Spec.SuccessThreshold,
		)

		if goal.Status.CurrentStreak >= goal.Spec.SuccessThreshold {
			// 🎉 Goal complete — the Riot "100 times in a row" moment
			goal.Status.Phase = vigilv1alpha1.GoalPhasePassed
			logger.Info("ConfidenceGoal PASSED",
				"streak", goal.Status.CurrentStreak,
				"totalRuns", goal.Status.TotalRuns,
			)

			// Always notify on PASSED — this is good news worth sharing
			r.notify(ctx, goal, notifyPayload{
				GoalName:    goal.Name,
				Event:       "GOAL_PASSED",
				StreakAfter: goal.Status.CurrentStreak,
				Threshold:   goal.Spec.SuccessThreshold,
				Environment: string(goal.Spec.Environment),
			})

			r.emitEvent(ctx, goal, corev1.EventTypeNormal, "GoalPassed",
				fmt.Sprintf("ConfidenceGoal passed: %d/%d consecutive successes achieved",
					goal.Status.CurrentStreak, goal.Spec.SuccessThreshold))

		} else {
			goal.Status.Phase = vigilv1alpha1.GoalPhaseRunning

			// Silent on success unless onlyOnFailure is false
			if goal.Spec.Notify != nil && !goal.Spec.Notify.OnlyOnFailure {
				r.notify(ctx, goal, notifyPayload{
					GoalName:    goal.Name,
					Event:       "RUN_PASSED",
					StreakAfter: goal.Status.CurrentStreak,
					Threshold:   goal.Spec.SuccessThreshold,
					Environment: string(goal.Spec.Environment),
				})
			}
		}
	}

	// --- 9. Persist status update ---
	if err := r.Status().Update(ctx, goal); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to update ConfidenceGoal status: %w", err)
	}

	// --- 10. Re-queue at next cron tick (unless PASSED) ---
	if goal.Status.Phase == vigilv1alpha1.GoalPhasePassed {
		return ctrl.Result{}, nil
	}

	nextTick := schedule.Next(now)
	requeueAfter := nextTick.Sub(now)
	logger.Info("run complete, re-queuing for next tick",
		"nextTick", nextTick,
		"requeueAfter", requeueAfter,
		"streak", goal.Status.CurrentStreak,
		"threshold", goal.Spec.SuccessThreshold,
	)

	return ctrl.Result{RequeueAfter: requeueAfter}, nil
}

// --- Helpers ---

// setPhase patches just the phase field — avoids full status update races
func (r *ConfidenceGoalReconciler) setPhase(ctx context.Context, goal *vigilv1alpha1.ConfidenceGoal, phase vigilv1alpha1.GoalPhase) error {
	patch := client.MergeFrom(goal.DeepCopy())
	goal.Status.Phase = phase
	return r.Status().Patch(ctx, goal, patch)
}

// markFailed transitions a goal to Failed and returns a terminal result
func (r *ConfidenceGoalReconciler) markFailed(ctx context.Context, goal *vigilv1alpha1.ConfidenceGoal, reason string) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	logger.Error(fmt.Errorf(reason), "marking ConfidenceGoal as Failed")

	goal.Status.Phase = vigilv1alpha1.GoalPhaseFailed
	goal.Status.LastFailureReason = reason

	if err := r.Status().Update(ctx, goal); err != nil {
		return ctrl.Result{}, err
	}

	r.emitEvent(ctx, goal, corev1.EventTypeWarning, "GoalFailed", reason)
	return ctrl.Result{}, nil // no requeue — operator intervention required
}

// parseCron parses a standard 5-field cron expression
func parseCron(expr string) (cron.Schedule, error) {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	return parser.Parse(expr)
}

// nextScheduledTime calculates the next run time from the last run.
// If the goal has never run, it returns now (run immediately).
func nextScheduledTime(schedule cron.Schedule, lastRun *metav1.Time, now time.Time) time.Time {
	if lastRun == nil || lastRun.IsZero() {
		// Never run before — run immediately
		return now
	}
	return schedule.Next(lastRun.Time)
}

// emitEvent records a Kubernetes event on the ConfidenceGoal object
func (r *ConfidenceGoalReconciler) emitEvent(ctx context.Context, goal *vigilv1alpha1.ConfidenceGoal, eventType, reason, message string) {
	// Event emission requires an EventRecorder; wired via manager in production.
	// For now, log it — the TODO is to inject recorder via SetupWithManager.
	logger := log.FromContext(ctx)
	logger.Info("EVENT", "type", eventType, "reason", reason, "message", message)
}

// --- Notification ---

// notifyPayload is what Vigil sends to Slack or a webhook
type notifyPayload struct {
	GoalName      string `json:"goalName"`
	Event         string `json:"event"` // STREAK_RESET | RUN_PASSED | GOAL_PASSED
	StreakBefore  int    `json:"streakBefore,omitempty"`
	StreakAfter   int    `json:"streakAfter"`
	Threshold     int    `json:"threshold"`
	FailureReason string `json:"failureReason,omitempty"`
	Environment   string `json:"environment"`
}

// notify sends a notification according to the goal's NotifyConfig.
// It respects onlyOnFailure — the core "stay silent when healthy" mechanic.
// Notifications are fire-and-forget; failures are logged but never block the reconciler.
func (r *ConfidenceGoalReconciler) notify(ctx context.Context, goal *vigilv1alpha1.ConfidenceGoal, payload notifyPayload) {
	if goal.Spec.Notify == nil {
		return
	}

	logger := log.FromContext(ctx)

	body, err := json.Marshal(payload)
	if err != nil {
		logger.Error(err, "failed to marshal notification payload")
		return
	}

	// Webhook notification
	if goal.Spec.Notify.Webhook != "" {
		go func() {
			notifyCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			req, err := http.NewRequestWithContext(notifyCtx, http.MethodPost, goal.Spec.Notify.Webhook, bytes.NewReader(body))
			if err != nil {
				logger.Error(err, "failed to create webhook request")
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Vigil-Goal", goal.Name)
			req.Header.Set("X-Vigil-Event", payload.Event)

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				logger.Error(err, "webhook notification failed", "url", goal.Spec.Notify.Webhook)
				return
			}
			defer resp.Body.Close()

			if resp.StatusCode >= 400 {
				logger.Error(fmt.Errorf("webhook returned %d", resp.StatusCode), "webhook notification failed")
			}
		}()
	}

	// Slack notification (Slack incoming webhook format)
	if goal.Spec.Notify.Slack != "" {
		go func() {
			slackMsg := buildSlackMessage(payload)
			slackBody, _ := json.Marshal(slackMsg)

			notifyCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			req, err := http.NewRequestWithContext(notifyCtx, http.MethodPost, goal.Spec.Notify.Slack, bytes.NewReader(slackBody))
			if err != nil {
				logger.Error(err, "failed to create Slack request")
				return
			}
			req.Header.Set("Content-Type", "application/json")

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				logger.Error(err, "Slack notification failed")
				return
			}
			defer resp.Body.Close()
		}()
	}
}

// slackMessage is the Slack incoming webhook payload format
type slackMessage struct {
	Text        string            `json:"text"`
	Attachments []slackAttachment `json:"attachments,omitempty"`
}

type slackAttachment struct {
	Color  string `json:"color"`
	Text   string `json:"text"`
	Footer string `json:"footer"`
}

// buildSlackMessage formats a human-readable Slack notification
func buildSlackMessage(p notifyPayload) slackMessage {
	switch p.Event {
	case "STREAK_RESET":
		return slackMessage{
			Text: fmt.Sprintf("⚠️ *Vigil* — streak reset on `%s`", p.GoalName),
			Attachments: []slackAttachment{{
				Color: "#ff4444",
				Text: fmt.Sprintf(
					"Streak was *%d*, reset to *0* (threshold: %d)\nEnvironment: `%s`\nReason: %s",
					p.StreakBefore, p.Threshold, p.Environment, p.FailureReason,
				),
				Footer: "vigil.io — fault injection",
			}},
		}
	case "GOAL_PASSED":
		return slackMessage{
			Text: fmt.Sprintf("✅ *Vigil* — `%s` has PASSED", p.GoalName),
			Attachments: []slackAttachment{{
				Color: "#36a64f",
				Text: fmt.Sprintf(
					"*%d/%d* consecutive successes achieved in `%s`.\nThis goal is now satisfied.",
					p.StreakAfter, p.Threshold, p.Environment,
				),
				Footer: "vigil.io — fault injection",
			}},
		}
	default:
		return slackMessage{
			Text: fmt.Sprintf("ℹ️ *Vigil* — `%s` run passed (%d/%d streak)",
				p.GoalName, p.StreakAfter, p.Threshold),
		}
	}
}
