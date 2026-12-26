# Building the final file

`internal/merge` makes one MKV file of the kept parts: `Make` plans, `Plan.Build` writes into the
staging folder and checks, `Built.Place` moves the file to its folder. ffmpeg copies the streams,
nothing is encoded, and the originals are only read. Issue 150 has the requirements.
`internal/building` does this in the background, one file after another, and lets go of the versions
afterwards. The form is in `internal/render/build.go`; what it does is in [build.md](build.md).

## Sync

Times in a file count from its first time stamp, those in a separate subtitle file from 0. The new
file's 0 is that of the picture's file. A sync map gives the file's time for a moment of the
picture; a hand-made nudge is added.

- **One offset:** all packets move by it. What falls before the start or after the picture's end is
  left out, in whole packets. A decoder's lead-in (AAC, Opus) is kept.
- **An offset that changes partway, sound:** the new stretch begins with the packet nearest to the
  change, and the old one ends with the last packet that is over by then.
- **The same, subtitles:** each line moves by the offset at its time. Lines in a scene that the picture
  lacks are left out. PGS and DVB packets there are put at the cut instead: each stays on the
  screen until the next, so the one that clears it must not get lost.
- **Another speed:** subtitles are stretched, their duration too. For sound see the next part.

### Another speed

Sound at another speed would have to be encoded again. The picture does not: only its time stamps change. So it
is stretched to the speed of the **default sound**, with its subtitles and chapters, and the plan says so. Other sound at
another speed than the default one is refused, also that of the picture's own file.

- A speed within 0.001% of the ratio of two usual frame rates (1001/1000, 25/24, ...) is taken for that
  ratio, as files state their rate rounded. The offset is then kept in the middle of the film.
- The new frame rate is written into the container. In a synthetic film of 2.5 hours slowed from 24 to 23.976, no
  picture was more than **1.3 ms** from its exact place.
- **The stream inside can still state the old rate** (H.264 and HEVC have a field for it), as no byte of it is changed.
  ffprobe and mpv 0.41 and 0.42 go by the container. A player that goes by the stream was not found, but no TV or
  other device was tried. One that does would play with the wrong rate, or drop or repeat a picture now and then.
- **HDR:** the data of HDR10, HDR10+ and Dolby Vision belongs to pictures and not to times, and comes along
  unchanged. Dolby Vision also states a level, which stands for a size *and* a rate: sped up from 24 to 25, a 4K film is above
  the level that it states (6, up to 24). Whether a device minds was not tried. Slowing down is no problem.
- ffmpeg gets the speed as `-itsscale`, not in a filter: it writes together what it reads at the same time, by the times
  before the filters. Otherwise sound and picture would be minutes apart in the file at the end.

### Cutting sound without encoding

Tried on 2026-12-25 with ffmpeg 9.1 and mpv 0.42 (`vo=null`, `ao=null`) on a synthetic stereo or 5.1 sweep. Two
seconds were cut out, and the decoded samples were compared with those of the original.
Nobody listened to it.

| Format | Samples that differ after the cut | Decoder or mpv complains |
| --- | --- | --- |
| TrueHD, FLAC | none | no |
| AC-3, E-AC-3 | 5 ms | no |
| DTS (core) | 8 ms | no |
| AAC | 21 ms | no |

Up to one packet can be missing at the cut (32 ms for AC-3, 85 ms for FLAC). mpv has picture and
sound within 2 ms of each other again a second later. **Longer holes do not work**: mpv plays what comes
after the hole at once, and picture and sound come apart. So a gap of more than 95 ms in the
middle is filled. A track that only begins late is fine.

DTS-HD is refused for cuts because ffmpeg cannot make a file to try it with. Dolby Atmos and passing
the sound on to a receiver were not tried either.

### Filling holes with silence

Where the version has nothing for the picture, silent packets are put in. ffmpeg's encoder makes them with the format,
layout, sample rate, packet length and (AC-3, E-AC-3, DTS) bit rate of the track. All packets of the original stay as
they are. Less than one packet stays empty. The plan warns with the place and length, and also if a track would be silent for more
than 5% of the film.

Tried with AC-3, E-AC-3, DTS (core), TrueHD, AAC and FLAC in stereo and 5.1, by decoding (ffmpeg 9.1 and 8.0.1) and in mpv 0.42
(`vo=null`, `ao=null`): the decoders do not complain, there is silence in the hole and the same samples before it, and
mpv has picture and sound up to 24 ms apart at the seams and less than 0.5 ms before and after. Nobody listened to it, and no
receiver was tried.

Before planning it, a piece of silence is made and compared with the track, since encoders quietly take the
nearest form that they can do. **Refused** is what cannot be made alike: Dolby Atmos, 7.1 (but for AAC and FLAC), DTS-HD, HE-AAC,
AAC from `.ts`, and the formats that cannot be cut.

ffmpeg cannot join packets of two streams into one track. So a first ffmpeg writes both as tracks of a Matroska stream, `renumber`
gives the silent blocks the number of the other track, and the ffmpeg that builds the file reads that from a pipe.

## The check

A file counts as built only after all of this. It reads the new file and every original whole again,
the new one from the disk where the system allows that (Linux).

1. **Layout** (ffprobe): the tracks in their order, codecs, languages, titles, flags, the headers of subtitles (styles of ASS, colors of VobSub), chapters, fonts (by
   hash), covers; size, pixel format, color tags, HDR10 values, HDR10+ and Dolby Vision of the picture.
2. **Content:** ffmpeg's `framemd5` gives an MD5 of every packet of the originals and of the new file.
   They must be the same, in the same order, with none missing or added. MD5 is enough here: it is about
   accidents, not attacks.
3. **Times:** every packet is within **2 ms** of where the plan has it, worked out from the original's time
   without the filters that built the file. Matroska counts whole milliseconds, and up to three
   roundings add up. The duration of text subtitles is checked the same way.
   Silence that was put in is made a second time, and has to be the same, in its place, and nowhere else.
4. **Decoding:** three seconds at the start, middle and end of the picture, and around each cut in
   the sound. A complaint of a decoder counts unless it has the same one about the original, there or at its end.

### Damaged originals

ffmpeg goes on after damage, and ends without an error where it can read no further. The copy would then
lack the same as the original, and match it. So the originals are watched while they are read for the check,
and the build is refused ("... is damaged or not complete") if one of these is so:

- ffmpeg reports an error of the file's structure, or a corrupt packet, or units of an H.264 or HEVC picture that do not fit.
- The picture or a sound track ends more than **2 seconds** before the length that the file states for it, or the
  whole file does so. All tracks are read for this, also those that are not used. A file without a length is refused.
- Sound in MP4 has a gap, which that format cannot have, or a `.ts` has no picture for half a second.

In 80 MKV files with damage in random places, with ffmpeg 9.1 and 8.0.1 each, every loss of packets was reported. What is not found:
damage inside a packet that leaves its length alone (the copy has it too, and plays the same way), and in a
`.ts`, which states no length, a cut at the end or small losses.
A gap that the sound of an MKV has by its times is no damage: it plays there the same way.

### Where the packets may differ

Matroska stores some streams in another form. The check brings both to the same one first:

- **H.264 and HEVC from `.ts`** have start codes, Matroska has lengths. The packets' number and times are
  compared as above, and the units between the codes one by one.
- **AAC from `.ts`** loses the header of each packet, which is taken off the original too.
- **PGS** from `.sup` or `.ts`: the pieces of one picture become one packet.

## What is refused before building

Sound at another speed than the default sound, holes in sound that cannot be filled, cuts in formats other than the six above, formats that MKV cannot take
(such as `mov_text` from MP4), and text subtitles that are not UTF-8. A damaged original is only found by the check, after
the file was written, which is then deleted.

## The name

That of the picture's version, with every part made true for the new file. Parts the name did not have
are added in the usual order. `x264` and `x265` are always written so. The groups come from the
`FROM_GROUP` tag of each track if the source is itself a merged file, else from its name.

`FROM_FILE` and `FROM_GROUP` are written to every track and are the lasting record: a library manager that
renames the file drops the groups from its name.

## Limits

- If the program is killed while it builds, a `.frankenmux-*.part` file stays in the staging folder until the program
  is started again. It is not deleted while another window builds. Only windows of the same user on the same computer
  know of each other, so two computers must not share a staging folder.
- A PGS subtitle that is on the screen at a moment where the version has less than the picture stays for
  the length of that gap.
- A VobSub picture knows its own duration, which a speed change does not touch.
