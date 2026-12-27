# SPDX-License-Identifier: GPL-3.0-or-later
# Makes dist\frankenmux: the program, ffmpeg, ffprobe, the DLLs they need and the license
# texts. With -Install it puts that folder at %LOCALAPPDATA%\Programs\frankenmux instead of
# the build that is there, with a Start menu entry and an entry under "Open with".
# It needs the build tools of docs/build.md; the folder does not.
param([switch]$Install)
$ErrorActionPreference = 'Stop'

function Assert-Done([string]$what) {
    if ($LASTEXITCODE -ne 0) { throw "$what failed ($LASTEXITCODE)" }
}

$repo = Split-Path -Parent $PSScriptRoot
$out = Join-Path $repo 'dist\frankenmux'
$place = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Programs\frankenmux'
$busy = "frankenmux is running from $place, or something else uses that folder. Close it and run this again. The build there is unchanged."

function Test-Running {
    [bool](Get-Process | Where-Object { $_.Path -and $_.Path.StartsWith("$place\", 'OrdinalIgnoreCase') })
}
if ($Install -and (Test-Running)) { throw $busy }

$bin = Split-Path -Parent (Get-Command gcc -CommandType Application | Select-Object -First 1).Source
$msys = Split-Path -Parent (Split-Path -Parent $bin)
$pacman = Join-Path $msys 'usr\bin\pacman.exe'
if (-not (Test-Path $pacman) -or -not (Test-Path "$bin\libmpv-2.dll")) {
    throw "The first gcc in the PATH must be the one of MSYS2 UCRT64, with mpv beside it; it is in $bin"
}

if (Test-Path $out) { Remove-Item $out -Recurse -Force }
New-Item -ItemType Directory -Force "$out\licenses" | Out-Null

# The program. -H windowsgui: Windows opens no console for it.
Push-Location $repo
try {
    $version = git describe --tags --always --dirty
    Assert-Done 'git describe'
    $env:CGO_ENABLED = '1'
    $env:CGO_LDFLAGS_ALLOW = '-l:cimgui\.a'
    $ldflags = "-H windowsgui -X gitea.nironwolf.com/nironwolf/frankenmux/internal/buildinfo.Version=$version"
    go build -tags 'mpvgl,imgui' -ldflags $ldflags -o "$out\frankenmux.exe" ./cmd/frankenmux
    Assert-Done 'go build'
    $modules = go list -deps -tags 'mpvgl,imgui' -f '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' ./cmd/frankenmux
    Assert-Done 'go list'
    $goroot = go env GOROOT
} finally { Pop-Location }
Copy-Item "$bin\ffmpeg.exe", "$bin\ffprobe.exe" $out

# The DLLs that these import, and the ones that those import. What MSYS2 does not have
# belongs to Windows.
$queue = [Collections.Generic.Queue[string]]::new()
Get-ChildItem $out -Filter *.exe | ForEach-Object { $queue.Enqueue($_.FullName) }
while ($queue.Count) {
    $file = $queue.Dequeue()
    $table = & "$bin\objdump.exe" -p $file
    Assert-Done "objdump $file"
    foreach ($line in $table) {
        if ($line -notmatch '^\s*DLL Name: (\S+)') { continue }
        $dll = $Matches[1]
        if ((Test-Path "$bin\$dll") -and -not (Test-Path "$out\$dll")) {
            Copy-Item "$bin\$dll" $out
            $queue.Enqueue("$out\$dll")
        }
    }
}

# License texts: ours, those of the Go modules and the fonts, and those of the MSYS2 packages.
Copy-Item "$repo\LICENSE", "$repo\THIRD_PARTY.md" $out
New-Item -ItemType Directory "$out\licenses\go" | Out-Null
Copy-Item "$goroot\LICENSE" "$out\licenses\go\LICENSE"
foreach ($module in $modules | Where-Object { $_ } | Sort-Object -Unique) {
    $path, $moduleVersion, $dir = $module -split '\|'
    $to = Join-Path "$out\licenses\go" (("$path@$moduleVersion") -replace '/', '_')
    $texts = Get-ChildItem $dir -File | Where-Object { $_.Name -match '^(LICEN[CS]E|COPYING|NOTICE)' }
    if (-not $texts) { throw "no license text in $path" }
    New-Item -ItemType Directory $to | Out-Null
    $texts | Copy-Item -Destination $to
}
New-Item -ItemType Directory "$out\licenses\fonts" | Out-Null
Copy-Item "$repo\internal\render\fonts\*OFL*" "$out\licenses\fonts"
$env:LC_ALL = 'C'
$files = Get-ChildItem $out -File | Where-Object { Test-Path "$bin\$($_.Name)" } | ForEach-Object { "/$(Split-Path -Leaf (Split-Path -Parent $bin))/bin/$($_.Name)" }
$packages = & $pacman -Qqo $files | Sort-Object -Unique
Assert-Done 'pacman -Qo'
$root = Join-Path $msys (Split-Path -Leaf (Split-Path -Parent $bin))
$have = @{}
foreach ($line in & $pacman -Ql $packages) {
    if ($line -notmatch '^(\S+) (/\S+?/share/(?:licenses/(.+[^/])|doc/([^/]+/(?:COPYING|LICENSE)[^/]*)))$') { continue }
    $have[$Matches[1]] = $true
    $from = Join-Path $msys $Matches[2]
    $to = Join-Path "$out\licenses" "$($Matches[3])$($Matches[4])"
    New-Item -ItemType Directory -Force (Split-Path -Parent $to) | Out-Null
    Copy-Item -LiteralPath $from $to
}
Assert-Done 'pacman -Ql'
# Some packages come without a text. These four are the same for everyone who uses them; what has
# a copyright line of its own is in packaging\licenses, by the name of the package.
Copy-Item "$root\share\licenses\libdvdcss\COPYING" "$out\licenses\GPL-2.0.txt"
Copy-Item "$root\share\licenses\glib2\COPYING" "$out\licenses\LGPL-2.1.txt"
Copy-Item "$root\share\licenses\libunistring\LICENSE.LIB" "$out\licenses\LGPL-3.0.txt"
Copy-Item "$root\share\licenses\openssl\LICENSE" "$out\licenses\Apache-2.0.txt"
$list = @('The programs and DLLs here that are not frankenmux come unchanged from these MSYS2 packages.',
    'Their sources: https://packages.msys2.org/ and https://repo.msys2.org/mingw/sources/',
    'Where a package has no folder here, its licence is one of GPL-2.0.txt, LGPL-2.1.txt, LGPL-3.0.txt,',
    'Apache-2.0.txt and ..\LICENSE (GPL 3).', '')
$missing = @()
foreach ($package in $packages) {
    $info = & $pacman -Qi $package
    Assert-Done 'pacman -Qi'
    $list += @($info | Where-Object { $_ -match '^(Name|Version|URL|Licenses) +:' }) + ''
    if ($have[$package]) { continue }
    $name = $package -replace '^mingw-w64-ucrt-x86_64-', ''
    if (Test-Path "$repo\packaging\licenses\$name.txt") {
        New-Item -ItemType Directory -Force "$out\licenses\$name" | Out-Null
        Copy-Item "$repo\packaging\licenses\$name.txt" "$out\licenses\$name\LICENSE"
    } elseif ($name -ne 'libx264' -and ($info -match '^Licenses +:(.*(BSD|ISC|MIT)|((?!GPL|Apache).)*$)')) { # x264 is GPL 2, but MSYS2 says "custom".
        $missing += $name
    }
}
if ($missing) {
    Write-Warning "no license text for $($missing -join ', '): put it in packaging\licenses\<name>.txt before giving this folder to anyone"
}
$list | Set-Content "$out\licenses\packages.txt" -Encoding UTF8
$size = (Get-ChildItem $out -Recurse -File | Measure-Object Length -Sum).Sum / 1MB
'{0}: {1}, {2:N0} MB' -f $out, $version, $size
if (-not $Install) { return }

# The new folder is complete before it takes the place of the old one. Windows would rename the
# folder of a running program, so whether one was started during the build is looked up again.
$new, $old = "$place.new", "$place.old"
foreach ($left in $new, $old) { if (Test-Path $left) { Remove-Item $left -Recurse -Force } }
New-Item -ItemType Directory -Force (Split-Path -Parent $place) | Out-Null
Copy-Item $out $new -Recurse
try {
    if (Test-Running) { throw }
    if (Test-Path $place) { [IO.Directory]::Move($place, $old) }
} catch {
    Remove-Item $new -Recurse -Force
    throw $busy
}
try { [IO.Directory]::Move($new, $place) } catch {
    if (Test-Path $old) { [IO.Directory]::Move($old, $place) }
    throw
}
if (Test-Path $old) { Remove-Item $old -Recurse -Force }

$exe = Join-Path $place 'frankenmux.exe'
$link = (New-Object -ComObject WScript.Shell).CreateShortcut((Join-Path ([Environment]::GetFolderPath('Programs')) 'frankenmux.lnk'))
$link.TargetPath = $exe
$link.WorkingDirectory = [Environment]::GetFolderPath('UserProfile')
$link.Description = 'Compare the versions of a title'
$link.Save()
$register = Start-Process $exe -ArgumentList '--register-open-with' -Wait -PassThru
if ($register.ExitCode -ne 0) { throw '"Open with" was not registered' }
"installed: $exe"
