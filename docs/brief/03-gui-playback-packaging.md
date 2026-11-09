# Language, GUI, playback and packaging

Use Go for business logic, persistence, filesystem/process handling, integrations and
job execution. Prefer a Go GUI if it supports the required playback properly. A small
HTML/CSS/TypeScript UI through Wails is acceptable if it materially improves the result;
keep the application core in Go and explain the tradeoff. Do not substitute a Python
application or an Electron application. External mpv/libmpv and FFmpeg dependencies are
acceptable; compiled Go does not mean the whole media stack must be one static binary.

Evaluate a small number of plausible desktop/rendering approaches, including Fyne or
Wails where appropriate. **Prove the rendering integration before building a large UI.**
Do not assume a webview can directly display libmpv output, or that native child-window
embedding works consistently across Windows, X11, Wayland and macOS. Explain any
platform-specific implementation and GPU requirements.

Use mpv/libmpv for real playback if practical. Investigate the render API and multi-input
composition. JSON IPC may be useful, but controlling two independent players does not
by itself provide synchronized decoded frames or a trustworthy wipe.

Early milestone: two real videos playing in one comparison surface with a movable wipe,
working seek/pause, consistent color interpretation and measured alignment. Demonstrate
that the selected approach has a viable Windows implementation before investing heavily
in integrations. If runtime validation is unavailable on a platform, say so precisely;
a cross-compiled binary is not proof of working playback.

Provide platform-specific build instructions and dependency diagnostics. Handle spaces,
Unicode, Windows drive letters, UNC/network paths and unavailable network shares. Use
argument arrays rather than shell interpolation. Discover dependencies with user-selectable
paths and clear version/capability checks. Document native-library requirements and
distribution/license considerations; do not promise a dependency-free executable.

