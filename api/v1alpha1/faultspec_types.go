package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// FaultType defines the type of fault to inject
// +kubebuilder:validation:Enum=pod-kill;network-partition;cpu-stress;memory-stress;pod-failure
type FaultType string

const (
	FaultTypePodKill          FaultType = "pod-kill"
	FaultTypeNetworkPartition FaultType = "network-partition"
	FaultTypeCPUStress        FaultType = "cpu-stress"
	FaultTypeMemoryStress     FaultType = "memory-stress"
	FaultTypePodFailure       FaultType = "pod-failure"
)

// FaultTarget defines what to target for fault injection
type FaultTarget struct {
	// Namespace to target
	Namespace string `json:"namespace"`

	// LabelSelector to select target pods
	// +optional
	LabelSelector map[string]string `json:"labelSelector,omitempty"`

	// Delta is the number of instances to kill at once
	// +kubebuilder:default=1
	Delta int `json:"delta,omitempty"`
}

// FaultSpecSpec defines the desired state of FaultSpec
type FaultSpecSpec struct {
	// Type of fault to inject
	Type FaultType `json:"type"`

	// Target defines what to inject the fault into
	Target FaultTarget `json:"target"`

	// Description of what this fault tests
	// +optional
	Description string `json:"description,omitempty"`
}

// FaultSpecStatus defines the observed state of FaultSpec
type FaultSpecStatus struct {
	// LastUsed is when this FaultSpec was last executed
	// +optional
	LastUsed *metav1.Time `json:"lastUsed,omitempty"`

	// UsageCount is how many times this fault has been injected
	UsageCount int64 `json:"usageCount,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Type",type="string",JSONPath=".spec.type"
// +kubebuilder:printcolumn:name="Namespace",type="string",JSONPath=".spec.target.namespace"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// FaultSpec is the Schema for defining a reusable fault injection template
type FaultSpec struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   FaultSpecSpec   `json:"spec,omitempty"`
	Status FaultSpecStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// FaultSpecList contains a list of FaultSpec
type FaultSpecList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []FaultSpec `json:"items"`
}

func init() {
	SchemeBuilder.Register(&FaultSpec{}, &FaultSpecList{})
}
