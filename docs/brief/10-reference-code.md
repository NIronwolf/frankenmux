# Existing code: optional reference, not a runtime dependency

The owner has a private Python prototype ("recycle review") that implements cached
probing, retention rules, sync holds, staging, packet checks and provenance. Its
location, and the related private notes, are in `local/reference.md` when present.

Understand its strengths and limits before adapting its ideas. Port the useful logic into
this Go project, or define a genuinely optional import adapter for its review output.
Do not ship a product that requires the prototype. The owner is its sole author, and
porting it is approved under [ADR 0001](../decisions/0001-license.md).

The prototype's surrounding material consists of private operational records, not
generic application configuration. Do not commit it, credentials, inventories, personal
infrastructure details or copyrighted media into this project. The software must build
and work without any of it.
