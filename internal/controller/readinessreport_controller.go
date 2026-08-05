package controller

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	vigilv1alpha1 "github.com/vigil-io/vigil/api/v1alpha1"
	"github.com/vigil-io/vigil/internal/scorer"
)

// ReadinessReportReconciler reconciles ReadinessReport objects.
//
// It is triggered by two events:
//  1. Direct changes to a ReadinessReport (e.g. new goalRefs added)
//  2. Changes to any ConfidenceGoal referenced by a ReadinessReport
//     (via the watches registered in SetupWithManager)
//
// This means the ReadinessReport score stays live — every time a ConfidenceGoal
// streak updates, the report recalculates within seconds.
//
// +kubebuilder:rbac:groups=vigil.io,resources=readinessreports,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=vigil.io,resources=readinessreports/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=vigil.io,resources=confidencegoals,verbs=get;list;watch
type ReadinessReportReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// NewReadinessReportReconciler constructs the reconciler
func NewReadinessReportReconciler(c client.Client, s *runtime.Scheme) *ReadinessReportReconciler {
	return &ReadinessReportReconciler{Client: c, Scheme: s}
}

// SetupWithManager registers the reconciler and sets up watches.
// The key watch: any ConfidenceGoal change triggers reconciliation of every
// ReadinessReport that references that goal — keeping scores always current.
func (r *ReadinessReportReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&vigilv1alpha1.ReadinessReport{}).
		// Watch ConfidenceGoals and map them back to their ReadinessReports
		Watches(
			&vigilv1alpha1.ConfidenceGoal{},
			handler.EnqueueRequestsFromMapFunc(r.findReportsForGoal),
		).
		Complete(r)
}

// Reconcile recalculates the ReadinessReport score from all referenced ConfidenceGoals.
func (r *ReadinessReportReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("readinessreport", req.NamespacedName)

	// --- 1. Fetch the ReadinessReport ---
	report := &vigilv1alpha1.ReadinessReport{}
	if err := r.Get(ctx, req.NamespacedName, report); err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get ReadinessReport: %w", err)
	}

	// --- 2. Fetch all referenced ConfidenceGoals ---
	goals := make([]vigilv1alpha1.ConfidenceGoal, 0, len(report.Spec.GoalRefs))
	missingGoals := []string{}

	for _, goalName := range report.Spec.GoalRefs {
		goal := &vigilv1alpha1.ConfidenceGoal{}
		key := types.NamespacedName{Name: goalName, Namespace: req.Namespace}

		if err := r.Get(ctx, key, goal); err != nil {
			if errors.IsNotFound(err) {
				// Goal referenced but doesn't exist yet — note it but continue
				missingGoals = append(missingGoals, goalName)
				logger.Info("referenced ConfidenceGoal not found", "goal", goalName)
				continue
			}
			return ctrl.Result{}, fmt.Errorf("failed to get ConfidenceGoal %s: %w", goalName, err)
		}
		goals = append(goals, *goal)
	}

	// --- 3. Calculate score and verdict via the scorer package ---
	score := scorer.Score(goals)
	verdict := scorer.Verdict(goals)
	summaries := scorer.GoalSummaries(goals)

	// Count passed goals
	passedGoals := 0
	for _, g := range goals {
		if g.Status.Phase == vigilv1alpha1.GoalPhasePassed {
			passedGoals++
		}
	}

	now := metav1.Now()

	// --- 4. Update the report status ---
	report.Status.Score = score
	report.Status.Verdict = verdict
	report.Status.Goals = summaries
	report.Status.TotalGoals = len(report.Spec.GoalRefs)
	report.Status.PassedGoals = passedGoals
	report.Status.LastUpdated = &now

	if err := r.Status().Update(ctx, report); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to update ReadinessReport status: %w", err)
	}

	logger.Info("ReadinessReport updated",
		"score", score,
		"verdict", verdict,
		"passed", passedGoals,
		"total", len(report.Spec.GoalRefs),
		"missing", missingGoals,
	)

	// No requeue needed — changes to ConfidenceGoals will trigger us via the watch
	return ctrl.Result{}, nil
}

// findReportsForGoal is the watch mapper: given a ConfidenceGoal, find all
// ReadinessReports in the same namespace that reference it, and return
// reconcile requests for each of them.
//
// This is what keeps ReadinessReports live without polling.
func (r *ReadinessReportReconciler) findReportsForGoal(ctx context.Context, obj client.Object) []reconcile.Request {
	goal, ok := obj.(*vigilv1alpha1.ConfidenceGoal)
	if !ok {
		return nil
	}

	reportList := &vigilv1alpha1.ReadinessReportList{}
	if err := r.List(ctx, reportList, client.InNamespace(goal.Namespace)); err != nil {
		return nil
	}

	requests := []reconcile.Request{}
	for _, report := range reportList.Items {
		for _, ref := range report.Spec.GoalRefs {
			if ref == goal.Name {
				requests = append(requests, reconcile.Request{
					NamespacedName: types.NamespacedName{
						Name:      report.Name,
						Namespace: report.Namespace,
					},
				})
				break // found — no need to check more refs in this report
			}
		}
	}

	return requests
}
