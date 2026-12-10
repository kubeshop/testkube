// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

//go:build !unix

package agentfiles

import "io/fs"

// hardLinks returns 1, because the toolkit writes the files on Linux only. The control plane
// builds this package on other systems too, and it does not call CheckLinks.
func hardLinks(fs.FileInfo) uint64 {
	return 1
}
