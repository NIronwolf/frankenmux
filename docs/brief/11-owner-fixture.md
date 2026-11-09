# Optional real-file example (owner workstation only)

The owner has a real validation case: two Blu-ray 1080p H.264 releases of the same film
(1920x800, 24000/1001, limited-range BT.709 matrix). One has EAC3 5.1 at about 10 Mbit/s;
the other has DTS 5.1 at about 15.6 Mbit/s plus a director commentary. There is also an
installed merged trial that uses the first release's video plus the second's commentary.
The first source declares BT.709 primaries and transfer; the second leaves them
unspecified. That makes it the reference case for the color-tagging failure described in
[06-color](06-color.md). Treating the missing fields as BT.709 is an explicit assumption, not proven
mastering intent. The trial validated track transfer, not visual superiority.

The paths and filenames live in `local/fixtures.md`. They are protected: never modify,
move or remove them. They must never be product defaults or test dependencies.

