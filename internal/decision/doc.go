// SPDX-License-Identifier: GPL-3.0-or-later

// Package decision is what a user's decision about a pair is made of: the
// request (outcome, selected components, note, overrides), its validation
// against the probed components, the evidence snapshot that is copied into
// frankenmux.db with it, and the reconsideration check that flags a saved
// decision whose evidence has gone out of date.
//
// Rules this package keeps:
//
//   - A decision is append-only (internal/store enforces it): a new decision
//     supersedes the previous one and nothing rewrites either.
//   - A decision copies everything it relied on, so clearing the cache never
//     removes evidence, and a later change of settings or of a file cannot
//     change what the decision says it was based on.
//   - Reconsideration is a flag worked out on every run. It is never stored and
//     changes nothing. Reasons are one of: a source's identity changed, a source
//     is missing, or the preferences changed in a way that changes the
//     recommendation for this pair.
//   - restore-candidate and removal-candidate are labels. Nothing in this
//     package, or anything that calls it, deletes, moves or replaces a file.
//
// The package reads no media file and runs no process: probes and fingerprints
// are given to it. It has no UI imports.
package decision
