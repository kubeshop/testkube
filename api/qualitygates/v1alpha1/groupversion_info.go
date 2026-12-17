// Package v1alpha1 contains the API schema of the Quality Gate resources.
// They live only in the Control Plane and are declared in YAML, to be applied
// by the CLI or, as custom resources, synced by a GitOps runner.
//
// Both paths share this schema and the rules in pkg/controlplane/declarative.
// Every Control Plane entity family has an API group of its own, and
// therefore a package of its own.
// +kubebuilder:object:generate=true
// +groupName=qualitygates.testkube.io
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// Group is the API group of the Quality Gate resources.
	Group = "qualitygates.testkube.io"

	// Version is the API version of the Quality Gate resources.
	Version = "v1alpha1"

	// GroupVersion is group version used to register these objects.
	GroupVersion = schema.GroupVersion{Group: Group, Version: Version}

	// SchemeBuilder is used to add go types to the GroupVersionKind scheme.
	SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme adds the types in this group-version to the given scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

func addKnownTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(GroupVersion,
		&QualityGate{},
		&QualityGateList{},
	)
	metav1.AddToGroupVersion(scheme, GroupVersion)
	return nil
}
