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
// files to the working directory of the step, because it trusts no other check. Only the toolkit
// knows the absolute path of each file, so only the toolkit refuses a file in a folder where the
// workflow processes keep their own data (CheckReserved). CheckReserved compares the names as
// text, so the toolkit also refuses a file whose path goes through a symbolic link (CheckLinks):
// a link can point to a reserved folder.
package agentfiles
