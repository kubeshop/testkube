package runner

import (
	"context"
	"strings"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/internal/crdcommon"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/mapper/testworkflows"
	"github.com/kubeshop/testkube/pkg/newclients/testworkflowtemplateclient"
)

type GlobalTemplateFactory func(environmentId string) (*testworkflowsv1.TestWorkflowTemplate, error)

func GlobalTemplateInline(yaml string) GlobalTemplateFactory {
	var globalTemplateInline *testworkflowsv1.TestWorkflowTemplate
	if yaml != "" {
		globalTemplateInline = new(testworkflowsv1.TestWorkflowTemplate)
		err := crdcommon.DeserializeCRD(globalTemplateInline, []byte("spec:\n  "+strings.ReplaceAll(yaml, "\n", "\n  ")))
		globalTemplateInline.Name = inlinedGlobalTemplateName
		if err != nil {
			log.DefaultLogger.Errorw("failed to unmarshal inlined global template", "error", err)
			globalTemplateInline = nil
		}
	}
	return func(_ string) (*testworkflowsv1.TestWorkflowTemplate, error) {
		return globalTemplateInline, nil
	}
}

func GlobalTemplateSourced(client testworkflowtemplateclient.TestWorkflowTemplateClient, name string) GlobalTemplateFactory {
	return func(environmentId string) (*testworkflowsv1.TestWorkflowTemplate, error) {
		tpl, err := client.Get(context.Background(), environmentId, name)
		if err != nil {
			return nil, err
		}
		return testworkflows.MapTemplateAPIToKube(tpl), nil
	}
}

// spawnedPodConfig keeps the part of the global template pod config that services and
// parallel workers inherit: where the pod may run and how it is tagged. Identity, security
// and lifetime settings (service account, securityContext, deadlines, nodeName...) stay
// with the main pod, because a service image may not run under them.
// Expressions in these fields are not resolved against the template's config.
func spawnedPodConfig(pod *testworkflowsv1.PodConfig) *testworkflowsv1.PodConfig {
	if pod == nil {
		return nil
	}
	out := &testworkflowsv1.PodConfig{
		Labels:           pod.Labels,
		Annotations:      pod.Annotations,
		NodeSelector:     pod.NodeSelector,
		Tolerations:      pod.Tolerations,
		Affinity:         pod.Affinity,
		ImagePullSecrets: pod.ImagePullSecrets,
	}
	if len(out.Labels) == 0 && len(out.Annotations) == 0 && len(out.NodeSelector) == 0 &&
		len(out.Tolerations) == 0 && out.Affinity == nil && len(out.ImagePullSecrets) == 0 {
		return nil
	}
	return out.DeepCopy()
}
