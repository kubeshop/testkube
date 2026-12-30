// Package mcp implements the Model Context Protocol server that lets AI assistants work with
// Testkube.
//
// It exposes tools across workflows, executions, artifacts and metadata through three entry
// points: `testkube mcp serve` (the CLI), the testkube/mcp-server Docker image, and the Control
// Plane's /mcp endpoint for each environment.
//
// Tools are designed around interfaces. A new tool goes in NewTools (tools/tools.go), which NewMCPServer
// registers; the hosted list in testkube-cloud-api's mcp_handler.go still registers its own.
//
// MCPServerConfig.Tools limits the server to the tools it names; empty offers every tool.
// `testkube mcp serve` fills it from the comma-separated --tools flag, or from TK_MCP_TOOLS when
// the flag isn't given, so the flag wins. Validate rejects a name NewTools doesn't know: a misspelt
// name would otherwise start a server that quietly lacks the tool. An endpoint probe runs only for
// a tool the list keeps, so a filtered server makes no startup request for a tool it won't offer.
//
// Every request to the Control Plane carries MCPServerConfig.Source as its User-Agent,
// "Testkube-MCP/<source>". The Control Plane reads it to attribute an audit event to the caller
// that made it, so a caller that sets no Source has its writes recorded as somebody else's.
//
// README.md in this directory describes the architecture, the tool patterns and usage examples.
// The Insights board tools keep their rules in the boards package; the tools package documents how
// they write, and how the Quality Gate tools depend on the Control Plane.
package mcp
