// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

// Package agentsettings holds the values of an agent step that the processor shares with the
// control plane and the dashboard.
//
// The processor refuses a thinking value that is not in ReasoningEfforts, so the execution fails
// before a pod starts. The control plane accepts the same values, so a change here is a change
// there too.
//
// The processor gives the stage of an agent step the category StageCategory. The dashboard shows
// the turns of an AI Agent only for a stage with this category.
//
// The package imports nothing, so the control plane can import it without the other packages of
// this repository.
package agentsettings
