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
// The AI Agent chooses each name and can read text from outside the organization, so the rules
// treat a name as untrusted. CheckName refuses a folder or file name that starts with "-",
// because a later step can give it to a tool that reads it as an option. It also refuses a
// ".git" folder or file in any case, because a later git command reads its configuration there.
//
// The control plane applies Check when the AI Agent writes a file, so the AI Agent gets the
// error and can correct the file in the same turn. testkube-cloud-api imports Check in
// internal/agentstep/service.go, so a change to the rules applies there after it updates its
// testkube version. The AI service of the control plane has a copy of the rules in TypeScript
// (js/packages/copilot/src/files/tools.ts), which must change together with this package.
//
// The toolkit applies the rules again before it writes the files to the working directory of
// the step, because it trusts no other check. Only the toolkit knows the absolute path of each
// file, so only the toolkit refuses a file in a folder where the workflow processes keep their
// own data (CheckReserved). CheckReserved compares the names as text, so the toolkit also refuses
// a file whose path goes through a symbolic link, or a file that exists with more than one hard
// link (CheckLinks): a link can point to a reserved folder or file.
package agentfiles
