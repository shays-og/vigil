package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// GoalEnvironment defines where the goal runs
// +kubebuilder:validation:Enum=qa;staging;production
type GoalEnvironment string

const (
	EnvironmentQA         GoalEnvironment = "qa"
	EnvironmentStaging    GoalEnvironment = "staging"
	EnvironmentProduction GoalEnvironment = "production"
)

// GoalPhase is the current phase of the ConfidenceGoal
// +kubebuilder:validation:Enum=Pending;Running;Passed;Failed;Paused
type GoalPhase string

const (
	GoalPhasePending GoalPhase = "Pending"
	GoalPhaseRunning GoalPhase = "Running"
	GoalPhasePassed  GoalPhase = "Passed"
	GoalPhaseFailed  GoalPhase = "Failed"
	GoalPhasePaused  GoalPhase = "Paused"
)

// NotifyConfig defines how to notify humans when intervention is needed
type NotifyConfig struct {
	// OnlyOnFailure means Vigil stays silent on success — notify only when human is needed
	// +kubebuilder:default=true
	OnlyOnFailure bool `json:"onlyOnFailure,omitempty"`

	// Slack webhook or channel to notify
	// +optional
	Slack string `json:"slack,omitempty"`

	// Webhook URL to POST results to
	// +optional
	Webhook string `json:"webhook,omitempty"`
}

// ConfidenceGoalSpec defines the desired state of ConfidenceGoal
type ConfidenceGoalSpec struct {
	// FaultRef references a FaultSpec by name
	FaultRef string `json:"faultRef"`

	// Schedule is a cron expression for when to run the fault
	// e.g. "30 * * * *" runs at 30 minutes past every hour
	Schedule string `json:"schedule"`

	// SuccessThreshold is how many consecutive passes needed to mark goal as PASSED
	// This is the Riot "pass 100 times in a row" concept
	// +kubebuilder:default=10
	SuccessThreshold int `json:"successThreshold"`

	// Environment where this goal runs
	// +kubebuilder:default=qa
	Environment GoalEnvironment `json:"environment,omitempty"`

	// Hypothesis is what you expect to happen when the fault is injected
	// Writing this down before running is a core Vigil principle
	Hypothesis string `json:"hypothesis"`

	// Notify defines how to alert humans when needed
	// +optional
	Notify *NotifyConfig `json:"notify,omitempty"`

	// Timeout in seconds for each individual fault run
	// +kubebuilder:default=120
	Timeout int `json:"timeout,omitempty"`
}

// ConfidenceGoalStatus defines the observed state of ConfidenceGoal
type ConfidenceGoalStatus struct {
	// Phase is the current lifecycle phase
	Phase GoalPhase `json:"phase,omitempty"`

	// CurrentStreak is consecutive successful runs so far
	CurrentStreak int `json:"currentStreak,omitempty"`

	// TotalRuns is the total number of times this goal has been executed
	TotalRuns int64 `json:"totalRuns,omitempty"`

	// TotalFailures is the total number of failures seen
	TotalFailures int64 `json:"totalFailures,omitempty"`

	// LastRunTime is when the goal last executed
	// +optional
	LastRunTime *metav1.Time `json:"lastRunTime,omitempty"`

	// LastFailureTime is when the goal last failed
	// +optional
	LastFailureTime *metav1.Time `json:"lastFailureTime,omitempty"`

	// LastFailureReason is why the last failure occurred
	// +optional
	LastFailureReason string `json:"lastFailureReason,omitempty"`

	// Conditions represent the latest available observations
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Fault",type="string",JSONPath=".spec.faultRef"
// +kubebuilder:printcolumn:name="Streak",type="integer",JSONPath=".status.currentStreak"
// +kubebuilder:printcolumn:name="Threshold",type="integer",JSONPath=".spec.successThreshold"
// +kubebuilder:printcolumn:name="Phase",type="string",JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Environment",type="string",JSONPath=".spec.environment"

// ConfidenceGoal is the Schema for defining how many times a fault must pass
// before a system is considered production-ready
type ConfidenceGoal struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ConfidenceGoalSpec   `json:"spec,omitempty"`
	Status ConfidenceGoalStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ConfidenceGoalList contains a list of ConfidenceGoal
type ConfidenceGoalList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ConfidenceGoal `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ConfidenceGoal{}, &ConfidenceGoalList{})
}
