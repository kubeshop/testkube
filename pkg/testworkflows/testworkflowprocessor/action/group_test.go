package action

import (
	"testing"

	"github.com/stretchr/testify/assert"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/action/actiontypes"
)

func TestGroup_Basic(t *testing.T) {
	input := actiontypes.NewActionList().
		// Configure
		Declare("init", "", "true").
		Declare("step1", "", "false").
		Declare("step2", "", "true", "init").
		Declare("step3", "", "true", "init").
		Result("init", "step2 && step3").
		Result("", "init").
		Start("").
		CurrentStatus("true").
		Start("init").
		// Step 1 is never running
		CurrentStatus("init").
		Start("step1").
		CurrentStatus("init").

		// Run step 2
		MutateContainer("step2", testworkflowsv1.ContainerConfig{
			Image:   "image:3.2.1",
			Command: common.Ptr([]string{"c", "d"}),
		}).
		Start("step2").
		Execute("step2", false, false).
		End("step2").
		CurrentStatus("init").

		// Run step 3
		MutateContainer("step3", testworkflowsv1.ContainerConfig{
			Image:   "image:3.2.1",
			Command: common.Ptr([]string{"c", "d"}),
		}).
		Start("step3").
		Execute("step3", false, false).
		End("step3").
		End("init").
		End("")

	setup := actiontypes.NewActionList().Setup(true, false, true)
	want := actiontypes.ActionGroups{
		append(setup, input[:12]...), // ends before containerConfig("step2")
		input[12:17],                 // ends before containerConfig("step3")
		input[17:],
	}
	got := Finalize(Group(input, false), false)
	assert.Equal(t, want, got)
}

func TestGroup_KubernetesAccessNeverSharesContainer(t *testing.T) {
	build := func(kubernetes bool) actiontypes.ActionList {
		list := actiontypes.NewActionList().
			Declare("user", "", "true").
			Declare("parallel", "", "true").
			Result("", "user && parallel").
			Start("").
			CurrentStatus("true").
			MutateContainer("user", testworkflowsv1.ContainerConfig{Image: "image:1", Command: common.Ptr([]string{"a"})}).
			Start("user").
			Execute("user", false, true).
			End("user").
			MutateContainer("parallel", testworkflowsv1.ContainerConfig{Image: "image:1", Command: common.Ptr([]string{"b"})}).
			Start("parallel").
			Execute("parallel", false, true).
			End("parallel").
			End("")
		for i := range list {
			if list[i].Execute != nil && list[i].Execute.Ref == "parallel" {
				list[i].Execute.Toolkit = true
				list[i].Execute.Kubernetes = kubernetes
			}
		}
		return list
	}

	// Two pure steps with the same container merge into one container
	assert.Len(t, Group(build(false), false), 1)

	// A step with the service account token keeps its own container
	groups := Group(build(true), false)
	assert.Len(t, groups, 2)
	for _, g := range groups {
		k, o := kubernetesAccess(g)
		assert.False(t, k && o)
	}
}
