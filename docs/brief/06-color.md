# Color correctness is essential

An earlier browser comparison falsely suggested one release was washed out. FFmpeg
extraction produced RGB PNGs with different metadata: one carried BT.709/gamma tags,
the other had no color tags. Their raw RGB values were almost identical, but the
browser could display them differently. Normal mpv playback did not show the same issue.

Design explicitly against this failure:

- Inspect range, matrix, primaries, transfer and HDR metadata for each source.
- Distinguish declared metadata from guessed values, and expose assumptions/overrides.
- Interpret each source correctly before bringing them into a common display space.
  Do not simply copy one source's metadata onto a composite of differently encoded inputs.
- Keep comparison processing consistent. Do not silently use different sharpening,
  debanding, interpolation or enhancement settings.
- Do not force all videos to SDR/BT.709. For unsupported HDR combinations, clearly mark
  the limitation and avoid implying a trustworthy brightness comparison.
- Validate against normal mpv playback, including the effective configuration. Support
  a reproducible comparison profile rather than silently loading arbitrary user scripts.
- Export correctly tagged stills. A browser screenshot is not proof of native player
  color accuracy, and headless tests cannot establish display correctness.

Do not market VMAF/SSIM/PSNR against one arbitrary encode as an objective winner. Such
metrics require a trusted reference for fidelity claims. No-reference heuristics may
inform review only if labeled with their limitations.

