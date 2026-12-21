package data

import (
	"fmt"
	"os"

	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/expressions/libs"
	"github.com/kubeshop/testkube/pkg/testworkflows/protectedpaths"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
)

func GetBaseTestWorkflowMachine() expressions.Machine {
	var wd, err = os.Getwd()
	if err != nil {
		fmt.Printf("warn: problem reading working directory: %s\n", err.Error())
		wd = "/"
	}
	fileMachine := libs.NewFsMachine(protectedpaths.RootFS(), wd)
	GetState() // load state
	return expressions.CombinedMachines(EnvMachine, StepMachine, StateMachine, fileMachine)
}

func ExecutionMachine() expressions.Machine {
	state := GetState()
	executionCfg := state.InternalConfig.Execution
	return testworkflowconfig.CreateExecutionMachine(&executionCfg)
}
