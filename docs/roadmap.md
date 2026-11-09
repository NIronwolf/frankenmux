# Roadmap

These milestones mirror the Gitea milestones. **Gitea is the source of truth** for each
issue's state and scope. This file records the intent and order of the milestones, and
changes only when a milestone is added, renamed, or redefined. Do not track progress here.

| Milestone | Goal | Exit criteria |
| --- | --- | --- |
| M0 Bootstrap | Buildable, tested skeleton | `make check` and CI green; CI required on `main`; synthetic media fixtures available |
| M1 Rendering proof | Retire the biggest risk first (brief 03, 05, 06) | Two real videos in one surface with a movable wipe, seek/pause/step, consistent color, measured sync; runs on Linux **and** the Windows laptop; ADR 0002 accepted |
| M2 Probe and evidence | Trustworthy facts about each source (brief 06, 07) | Probing, color metadata (declared vs assumed), persistent cache keyed by file identity, staleness detection |
| M3 Comparator UI and settings | The real review surface (brief 04, 05) | Wipe, A/B and side-by-side modes, audio switching, zoom/pan; settings with a versioned schema and editable preference defaults |
| M4 Queue and decisions | The primary review loop (brief 02, 07) | Manual pairs, queue, component selection, saved decisions with evidence and preference versions |
| M5 Merge and staging | Verified combined output (brief 08) | Merge plans, stream-copy staging, verification, provenance naming and manifest |
| M6 Integrations | Optional adapters (brief 09, 10) | Radarr/Sonarr read-only context, path mappings, prior-prototype import adapter |

Later, not yet scheduled: end-user documentation wiki, release packaging and
installers, macOS runtime validation.
