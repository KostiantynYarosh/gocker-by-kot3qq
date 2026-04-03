//go:build windows

package main

import _ "embed"

// agentBinary is the Linux wingocker-agent binary embedded at compile time.
// Build order (see Makefile):
//  1. make agent        → builds cmd/wingocker/embedded/wingocker-agent
//  2. make wingocker    → builds this binary, embedding the agent inside it
//
//go:embed embedded/wingocker-agent
var agentBinary []byte
