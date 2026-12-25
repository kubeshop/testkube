// Package k8sevent writes Testkube events as Kubernetes Events in the runner namespace.
//
// The loader subscribes to AllEventTypes, including become-qualitygate-passed, blocked,
// pending and held. MapAPIToCRD sets Action for those types to the verdict name, because
// the Kubernetes Events API rejects an Event whose action is empty. The involved object
// is the Quality Gate, and the labels are QualityGateVerdictChange.Labels.
package k8sevent
