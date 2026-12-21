// Package protectedpaths names the paths of a workflow pod that a workflow may not read, write or cover through
// Testkube itself (TKC-8236), and gives the root filesystem that the expression engine, the tarball writer and the
// artifacts walker of the toolkit and the init process read through.
//
//   - Secret paths (Secret): the service account tokens (/var/run/secrets, /run/secrets), the pull secrets of the
//     toolkit (/.tktw-pull-secrets), /proc and /sys. RootFS refuses them after it resolves symlinks, so
//     {{ file("/var/run/secrets/kubernetes.io/serviceaccount/token") }}, a /proc/self/root/... route or a symlink in a
//     shared volume cannot copy the token into a worker spec or a transfer tarball.
//   - System paths (System): the binaries, libraries and configuration of the toolkit image and the secret paths. In a
//     container with the token no workflow volume may cover them, and no transfer source or fetch destination may
//     overlap them.
//
// A step can still read these files from its own shell when it has them; the package only keeps Testkube from doing it
// on the workflow's behalf in a container that holds the service account token.
package protectedpaths
