// Package scorer implements Vigil's confidence scoring engine.
// It answers the core question: "Is this system ready to ship?"
package scorer

import (
	vigilv1alpha1 "github.com/vigil-io/vigil/api/v1alpha1"
)

// Score calculates a 0-100 readiness score from a list of ConfidenceGoals.
// A goal contributes its full weight only when its streak >= threshold.
// Partial credit is given proportionally to encourage progress visibility.
func Score(goals []vigilv1alpha1.ConfidenceGoal) int {
	if len(goals) == 0 {
		return 0
	}

	var totalWeight float64
	var earnedWeight float64

	for _, g := range goals {
		threshold := g.Spec.SuccessThreshold
		if threshold <= 0 {
			threshold = 1
		}
		streak := g.Status.CurrentStreak

		totalWeight += float64(threshold)

		// Partial credit: streak / threshold, capped at 1.0
		progress := float64(streak) / float64(threshold)
		if progress > 1.0 {
			progress = 1.0
		}
		earnedWeight += float64(threshold) * progress
	}

	return int((earnedWeight / totalWeight) * 100)
}

// Verdict returns the ReadinessVerdict based on score and goal phases.
// READY requires all goals to be in Passed phase.
// IN_PROGRESS means at least one goal is Running.
// NOT_READY means one or more goals have failed.
func Verdict(goals []vigilv1alpha1.ConfidenceGoal) vigilv1alpha1.ReadinessVerdict {
	if len(goals) == 0 {
		return vigilv1alpha1.VerdictUnknown
	}

	hasFailed := false
	hasRunning := false
	allPassed := true

	for _, g := range goals {
		switch g.Status.Phase {
		case vigilv1alpha1.GoalPhaseFailed:
			hasFailed = true
			allPassed = false
		case vigilv1alpha1.GoalPhaseRunning, vigilv1alpha1.GoalPhasePending:
			hasRunning = true
			allPassed = false
		case vigilv1alpha1.GoalPhasePassed:
			// contributes to allPassed
		default:
			allPassed = false
		}
	}

	if hasFailed {
		return vigilv1alpha1.VerdictNotReady
	}
	if allPassed {
		return vigilv1alpha1.VerdictReady
	}
	if hasRunning {
		return vigilv1alpha1.VerdictInProgress
	}
	return vigilv1alpha1.VerdictUnknown
}

// GoalSummaries builds the per-goal breakdown for a ReadinessReport status
func GoalSummaries(goals []vigilv1alpha1.ConfidenceGoal) []vigilv1alpha1.GoalSummary {
	summaries := make([]vigilv1alpha1.GoalSummary, 0, len(goals))

	for _, g := range goals {
		threshold := g.Spec.SuccessThreshold
		if threshold <= 0 {
			threshold = 1
		}
		streak := g.Status.CurrentStreak

		progress := (streak * 100) / threshold
		if progress > 100 {
			progress = 100
		}

		summaries = append(summaries, vigilv1alpha1.GoalSummary{
			Name:             g.Name,
			CurrentStreak:    streak,
			SuccessThreshold: threshold,
			Phase:            g.Status.Phase,
			ProgressPercent:  progress,
		})
	}

	return summaries
}
