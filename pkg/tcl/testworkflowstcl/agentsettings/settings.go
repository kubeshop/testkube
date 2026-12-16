// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package agentsettings

// ReasoningEfforts are the values that the thinking setting of an agent step accepts. The
// descriptions of the thinking field in api/testworkflows/v1 and api/v1/testkube.yaml list the
// same values, so change them together.
var ReasoningEfforts = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

// StageCategory is the category of the stage that runs the AI Agent of an agent step.
const StageCategory = "Run AI Agent"
