// Package conformance holds the provider conformance suite: the scenarios
// every OpenFeature provider must pass (PLAN T10; SPEC §7.3), the fake
// server they run against, and the runner. See README.md.
package conformance

import "embed"

// Scenarios are the suite's scenario files, under scenarios/.
//
//go:embed scenarios/*.yaml
var Scenarios embed.FS
