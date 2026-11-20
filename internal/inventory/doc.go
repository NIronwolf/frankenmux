// SPDX-License-Identifier: GPL-3.0-or-later

// Package inventory is the pair list and the review queue behind
// `frankenmux pair` and `frankenmux queue`: adding manual pairs, checking the
// state of their files, working out each pair's queue state, choosing the next
// pair to review, and preparing a pair to be opened (fingerprinting its files,
// launching the comparator).
//
// It stores nothing itself: pairs and sources live in internal/store
// (frankenmux.db), probes and fingerprints in internal/cache. It never writes
// to a media file: files are only statted and, when the user opens a pair,
// read for their partial fingerprint. It has no UI imports.
//
// Whether a pair is "decided" or "needs reconsideration" comes from a Decider.
// Decisions do not exist yet; NoDecisions says so for every pair, and the
// decisions work plugs in its own Decider without touching the queue code.
package inventory
