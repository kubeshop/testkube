// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

// Package agentfiles holds the rules for the files that an AI Agent writes in the turn of an
// agent step.
//
// The control plane applies them when the AI Agent writes a file, so the AI Agent gets the error
// and can correct the file in the same turn. The toolkit applies them again before it writes the
// files to the results folder of the step, because it trusts no other check. The toolkit also
// refuses a file whose path goes through a symbolic link (CheckLinks), because a link can take
// the file out of that folder.
package agentfiles
