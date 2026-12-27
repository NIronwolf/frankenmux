# Radarr

What the program asks Radarr, and how it decides whether a file would be replaced
(`internal/radarr`, issue #154), and what it tells Radarr about changed files (issue #182). What the person sees is in [build](build.md).

## What is compared

The file is compared with each other version of its title: what Radarr finds later is a
release like one of them. In the panel the file is the version in the main library (a final
file before its originals). In the list of final files it is the new file, compared also with
the versions it was built from, if they are gone by then.

Only names are compared. Radarr reads each one (`GET /api/v3/parse`), without the file's
ending, and says its quality, custom formats and total score. So two things can differ from
what Radarr does with a real download: formats that go by size, indexer flags or what is in the
file, and a file that Radarr knows by the name it was downloaded with.

## The film

Radarr matches a name by title and year and does not use an ID in it. So the program looks for
`tmdb-` and `tt...` in the names and the file's folder first, and asks for that film. An IMDb ID
needs Radarr's list of films, which is read once a session. An ID that Radarr does not
have is an unknown film; the title is not tried then, as it could be another film's. A name
whose title Radarr does not find is read again with Radarr's own title and year.

## The rule

It is that of Radarr's source (`UpgradableSpecification` and the checks around it), with the
film's own profile:

1. The other version must be wanted: its quality is allowed, and its score is not below
   `minFormatScore`. That is also how a format with -9999 bans a release.
2. Nothing replaces a file that has reached both cutoffs, but a proper or repack of the same quality.
3. The higher quality in the profile's order wins, up to the cutoff. Those in one group are equal.
4. Then a proper or repack, by `downloadPropersAndRepacks`. A repack must be of the same group.
5. Then the higher total score, by at least `minUpgradeFormatScore`, up to `cutoffFormatScore`.

With upgrades off only a proper or repack counts. Left out: Radarr does not take a proper by
itself for a file of more than a week, though a search still does.

## After a change

When this program has placed, moved, marked, unmarked or deleted a file in the main library, it asks
Radarr to rescan that film: `POST /api/v3/command` with `{"name":"RescanMovie","movieId":N}`.
Otherwise Radarr would judge the film by the old file until its own rescan, once a day by default.

- It is sent 5 seconds after the last change, once for each film. Quitting sends what is waiting,
  but waits no longer than 2 seconds for it.
- The film is found as above. For one that Radarr does not know nothing is sent or said.
- A failure is said in one line and not tried again. The daily rescan finds the change. The same goes for a
  change during a rescan that is still running, as Radarr does not queue the same one twice.
- Radarr looks only in the film's folder as it has it. What it does there are its own rules: with *Unmonitor
  Deleted Movies* on it unmonitors a film whose file is gone, as at its daily rescan.
- The program asks for no search. Radarr's rescan starts one only for a film that was just added there
  with a search and not scanned yet.
- Media servers are not told. They find changes by their own scans.

This was read in the source of Radarr 7.1.2 (`RescanMovieCommand`, `CommandController`,
`DiskScanService`). It has been tried only with the made-up Radarr of the tests.

## Requests

- All in the background, with a timeout of 8 seconds (30 for the list of films). Answers are
  kept for the session; one that could not be had is asked for again after 30 seconds.
  Saving the form forgets all of them, which is the way to ask again after a change in Radarr.
- There are two writes. One is the rescan above. The other is `PUT /api/v3/movie/editor` with one film's number
  and `monitored: false`, after a click. Radarr's answer must say that the film is unmonitored.
- The key goes in the `X-Api-Key` header to the address that was entered and nowhere else: no
  redirect is followed and no proxy is used. It is in no message.
- Address and key are in `radarr.json` in the config directory, readable by this user only
  (on Windows by the rights of the user's profile). It is not part of `settings.json`, which is
  kept in copies. The key is not encrypted.
