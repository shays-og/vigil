// Package engine implements Vigil's fault injection executor.
// It translates a FaultSpec into real Kubernetes API actions.
package engine

import (
	"context"
	"fmt"
	"math/rand"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	vigilv1alpha1 "github.com/vigil-io/vigil/api/v1alpha1"
)

// Executor runs fault injections against a Kubernetes cluster
type Executor struct {
	client client.Client
}

// NewExecutor creates a new fault injection executor
func NewExecutor(c client.Client) *Executor {
	return &Executor{client: c}
}

// ExecuteResult is the outcome of a single fault injection run
type ExecuteResult struct {
	// Success indicates the fault was injected and the system recovered
	Success bool

	// PodsAffected lists the pod names that were targeted
	PodsAffected []string

	// FailureReason is why the injection or recovery failed
	FailureReason string
}

// Execute runs a FaultSpec against the cluster and returns the result.
// This is the hot path — it must be fast and non-blocking.
func (e *Executor) Execute(ctx context.Context, fault vigilv1alpha1.FaultSpec) (*ExecuteResult, error) {
	switch fault.Spec.Type {
	case vigilv1alpha1.FaultTypePodKill:
		return e.executePodKill(ctx, fault)
	case vigilv1alpha1.FaultTypePodFailure:
		return e.executePodFailure(ctx, fault)
	case vigilv1alpha1.FaultTypeCPUStress:
		return e.executeCPUStress(ctx, fault)
	case vigilv1alpha1.FaultTypeMemoryStress:
		return e.executeMemoryStress(ctx, fault)
	case vigilv1alpha1.FaultTypeNetworkPartition:
		return e.executeNetworkPartition(ctx, fault)
	default:
		return nil, fmt.Errorf("unknown fault type: %s", fault.Spec.Type)
	}
}

// executePodKill selects delta random pods matching the target and deletes them.
// This is the most fundamental FIT action — equivalent to kill -9 in MMF.
func (e *Executor) executePodKill(ctx context.Context, fault vigilv1alpha1.FaultSpec) (*ExecuteResult, error) {
	pods, err := e.listTargetPods(ctx, fault)
	if err != nil {
		return nil, err
	}
	if len(pods) == 0 {
		return &ExecuteResult{
			Success:       false,
			FailureReason: "no pods matched the target selector",
		}, nil
	}

	targets := selectRandom(pods, fault.Spec.Target.Delta)
	affected := make([]string, 0, len(targets))

	for _, pod := range targets {
		if err := e.client.Delete(ctx, &pod); err != nil {
			return &ExecuteResult{
				Success:       false,
				PodsAffected:  affected,
				FailureReason: fmt.Sprintf("failed to delete pod %s: %v", pod.Name, err),
			}, nil
		}
		affected = append(affected, pod.Name)
	}

	return &ExecuteResult{
		Success:      true,
		PodsAffected: affected,
	}, nil
}

// executePodFailure sets a pod's container image to an invalid one, simulating failure
func (e *Executor) executePodFailure(ctx context.Context, fault vigilv1alpha1.FaultSpec) (*ExecuteResult, error) {
	// TODO: implement via pod annotation injection
	return &ExecuteResult{Success: false, FailureReason: "pod-failure not yet implemented"}, nil
}

// executeCPUStress injects CPU pressure via a stress sidecar
func (e *Executor) executeCPUStress(ctx context.Context, fault vigilv1alpha1.FaultSpec) (*ExecuteResult, error) {
	// TODO: implement via ephemeral container with stress-ng
	return &ExecuteResult{Success: false, FailureReason: "cpu-stress not yet implemented"}, nil
}

// executeMemoryStress injects memory pressure via a stress sidecar
func (e *Executor) executeMemoryStress(ctx context.Context, fault vigilv1alpha1.FaultSpec) (*ExecuteResult, error) {
	// TODO: implement via ephemeral container with stress-ng
	return &ExecuteResult{Success: false, FailureReason: "memory-stress not yet implemented"}, nil
}

// executeNetworkPartition injects network chaos via NetworkPolicy
func (e *Executor) executeNetworkPartition(ctx context.Context, fault vigilv1alpha1.FaultSpec) (*ExecuteResult, error) {
	// TODO: implement via NetworkPolicy injection
	return &ExecuteResult{Success: false, FailureReason: "network-partition not yet implemented"}, nil
}

// listTargetPods returns all pods in the target namespace matching the label selector
func (e *Executor) listTargetPods(ctx context.Context, fault vigilv1alpha1.FaultSpec) ([]corev1.Pod, error) {
	podList := &corev1.PodList{}
	opts := []client.ListOption{
		client.InNamespace(fault.Spec.Target.Namespace),
		client.MatchingLabels(fault.Spec.Target.LabelSelector),
	}

	if err := e.client.List(ctx, podList, opts...); err != nil {
		return nil, fmt.Errorf("failed to list pods: %w", err)
	}

	// Only return Running pods — never target pods that are already unhealthy
	running := make([]corev1.Pod, 0)
	for _, pod := range podList.Items {
		if pod.Status.Phase == corev1.PodRunning {
			running = append(running, pod)
		}
	}

	return running, nil
}

// selectRandom picks n random items from a pod slice without replacement
func selectRandom(pods []corev1.Pod, n int) []corev1.Pod {
	if n >= len(pods) {
		return pods
	}
	shuffled := make([]corev1.Pod, len(pods))
	copy(shuffled, pods)
	rand.Shuffle(len(shuffled), func(i, j int) {
		shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
	})
	return shuffled[:n]
}
