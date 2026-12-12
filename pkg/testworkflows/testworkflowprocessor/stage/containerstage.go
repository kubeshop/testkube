package stage

import (
	"slices"

	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/rand"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/imageinspector"
)

var BypassToolkitCheck = testworkflowsv1.EnvVar{
	EnvVar: corev1.EnvVar{
		Name:  "TK_TC_SECURITY",
		Value: rand.String(20),
	},
}

var BypassPure = testworkflowsv1.EnvVar{
	EnvVar: corev1.EnvVar{
		Name:  "TK_TC_PURE",
		Value: rand.String(20),
	},
}

type containerStage struct {
	stageMetadata
	stageLifecycle
	container Container
	pure      bool
	helper    bool
	operation bool
}

type ContainerStage interface {
	Stage
	Container() Container
	IsToolkit() bool

	SetPure(pure bool) ContainerStage
	Pure() bool

	// SetHelper marks a stage that runs a part of the step of its parent group, for example the
	// upload of the artifacts. The stage gets its own id, but the step expressions in it mean the
	// parent step.
	SetHelper(helper bool) ContainerStage
	Helper() bool

	// SetOperation marks the stage that runs the operation of its step, such as shell, run or
	// execute. A helper stage of the step reads the results directory of this stage.
	SetOperation(operation bool) ContainerStage
	Operation() bool
}

func NewContainerStage(ref string, container Container) ContainerStage {
	return &containerStage{
		stageMetadata: stageMetadata{ref: ref},
		container:     container.CreateChild(),
	}
}

func (s *containerStage) Len() int {
	return 1
}

func (s *containerStage) Signature() Signature {
	return &signature{
		RefValue:      s.ref,
		IdValue:       s.id,
		NameValue:     s.name,
		CategoryValue: s.category,
		OptionalValue: s.optional,
		NegativeValue: s.negative,
		ChildrenValue: nil,
	}
}

func (s *containerStage) FullSignature() Signature {
	return s.Signature()
}

func (s *containerStage) ContainerStages() []ContainerStage {
	return []ContainerStage{s}
}

func (s *containerStage) GetImages(isGroupNeeded bool) map[string]bool {
	return map[string]bool{s.container.Image(): s.container.NeedsImageData(isGroupNeeded)}
}

func (s *containerStage) Flatten() []Stage {
	return []Stage{s}
}

func (s *containerStage) ApplyImages(images map[string]*imageinspector.Info, imageNameResolutions map[string]string) error {
	originalImageName := s.container.Image()
	return s.container.ApplyImageData(images[originalImageName], imageNameResolutions[originalImageName])
}

func (s *containerStage) Resolve(m ...expressions.Machine) error {
	err := s.container.Resolve(m...)
	if err != nil {
		return errors.Wrap(err, "stage container")
	}
	return expressions.Simplify(s, m...)
}

func (s *containerStage) Container() Container {
	return s.container
}

func (s *containerStage) HasPause() bool {
	return s.paused
}

func (s *containerStage) IsToolkit() bool {
	return s.container.IsToolkit()
}

func (s *containerStage) Pure() bool {
	return s.pure || slices.Contains(s.container.Env(), BypassPure)
}

func (s *containerStage) SetPure(pure bool) ContainerStage {
	s.pure = pure
	return s
}

func (s *containerStage) Helper() bool {
	return s.helper
}

func (s *containerStage) SetHelper(helper bool) ContainerStage {
	s.helper = helper
	return s
}

func (s *containerStage) Operation() bool {
	return s.operation
}

func (s *containerStage) SetOperation(operation bool) ContainerStage {
	s.operation = operation
	return s
}
