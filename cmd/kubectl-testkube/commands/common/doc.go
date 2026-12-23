// Package common holds what the CLI commands share: the client, flags, Helm options, input
// helpers and the update check.
//
// # Update check
//
// update_check.go implements MaybeNotifyNewerRelease (a hint after each command) and
// CheckComponentsStatus (the per-component report `testkube version` renders). Both consult
// pkg/cliruntime to skip in CI, Docker and Kubernetes contexts, and honor the --output flag and
// the TESTKUBE_DISABLE_UPDATE_CHECK=1 opt-out, which suppresses both. The CLI persists
// lastUpdateCheckAt and latestKnownVersion in ~/.testkube/config.json to throttle the hint to once
// per day.
//
// install_source.go classifies how the running binary was installed (Homebrew, Chocolatey, APT,
// install.sh, Docker, go install, unknown) by inspecting the resolved os.Executable path and the
// Docker context; the classification picks the upgrade command the hint shows. A new install
// channel extends DetectInstallSource and adds a case to install_source_test.go that exercises
// the new path under the relevant goos. A new CI, runtime or AI-tool detection belongs in
// pkg/cliruntime, so telemetry and the update check stay in sync.
//
// # Login without a terminal
//
// GetClient (client.go) uses ui.StdinIsInteractive to refuse starting a login when a token
// refresh fails with no terminal present, the same way the email-link branch beside it does.
//
// # Shell completion of names
//
// completion.go completes resource names on a tab press: CompleteTestWorkflowNames and
// CompleteTestWorkflowTemplateNames for the name argument (nothing once it is set), and
// CompleteTestWorkflowNameFlag for flags that take a workflow name. They build the client with
// getClient and allowLogin false, so an expired login fails instead of opening a browser, and
// they give up after completionTimeout. Any error offers no candidates and prints nothing, since
// whatever the command writes becomes completion output. The root command skips its persistent
// hooks (context validation, telemetry, the update check) for cobra's __complete command.
//
// # File input
//
// A flag that names a file to read takes - for the command's standard input (ReadFileOrStdin in
// input.go), so content can be piped: `cat payload.json | testkube create webhook
// --payload-template -`. Read new file flags through it, and use cmd.InOrStdin rather than
// os.Stdin so tests can supply the input.
//
// # Upgrading with --reuse-values
//
// `testkube upgrade --reuse-values` passes Helm's --reuse-values. Helm applies --set over reused
// values, so in that mode prepareCommonHelmArgs sends only the settings of flags the user passed
// (HelmOptions.ExplicitFlags, sendsFlag and sendsAnyFlag in helper.go): a flag default such as
// --no-postgres=false would otherwise silently override what the release had set. A new
// flag-derived Helm setting must go through sendsFlag.
//
// Never gate on a value being non-empty: ProcessMasterFlags composes a runner's control plane
// addresses from default prefixes and the root domain, so they always are, and sending them would
// point a runner of a custom control plane at SaaS. The flag lists (agentURIFlags, uiURIFlags)
// must name every flag ProcessMasterFlags reads for an address, the --*-uri-override flags
// included, or that flag is silently ignored. A runner's disabled MinIO, MongoDB and PostgreSQL
// are always sent.
//
// # Database defaults
//
// The API server stores its data in PostgreSQL only: MongoDB is no longer supported, and an
// installation still on it moves its data with the testkube chart's convert Job. The CLI
// installs PostgreSQL unless --no-postgres is passed (for an external database configured in
// the values). --no-mongo is deprecated: MongoDB is never installed, and when the flag is sent
// it only turns the bundled MongoDB off (mongodb.enabled=false). Neither flag sends
// testkube-api.mongodb or testkube-api.postgresql, so a database configured in the values is
// kept. An upgrade of a release whose API still runs on MongoDB is stopped by the chart's
// preflight guard (k8s/helm/testkube/templates/database-preflight.yaml), whose message gives
// the migration steps.
package common
