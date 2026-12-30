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
	container     Container
	pure          bool
	startsWorkers bool
	stopsServices bool
}

type ContainerStage interface {
	Stage
	Container() Container
	IsToolkit() bool

	SetPure(pure bool) ContainerStage
	Pure() bool

	// SetStartsWorkers marks a toolkit stage that starts parallel workers or services.
	SetStartsWorkers(startsWorkers bool) ContainerStage
	StartsWorkers() bool

	// SetStopsServices marks the toolkit stage that stops services.
	SetStopsServices(stopsServices bool) ContainerStage
	StopsServices() bool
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

func (s *containerStage) StartsWorkers() bool {
	return s.startsWorkers
}

func (s *containerStage) SetStartsWorkers(startsWorkers bool) ContainerStage {
	s.startsWorkers = startsWorkers
	return s
}

func (s *containerStage) StopsServices() bool {
	return s.stopsServices
}

func (s *containerStage) SetStopsServices(stopsServices bool) ContainerStage {
	s.stopsServices = stopsServices
	return s
}
