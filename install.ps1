# Installs beagle, the Beagle CRM command line, on Windows.
#
#   irm https://beaglecrm.uk/install-cli.ps1 | iex
#
# It downloads the newest published build, checks it against the release's
# SHA-256 checksum, puts beagle.exe in %LOCALAPPDATA%\Programs\beagle and adds
# that folder to your PATH. It does not need administrator rights.
#
#   $env:BEAGLE_INSTALL_DIR   where to put it
#   $env:BEAGLE_VERSION       a version to install instead of the newest, e.g. v1.2.3
function Install-Beagle {
    # Set here, not at the top: under `irm … | iex` the top of this file is
    # the caller's own session, and the setting would outlive the install.
    $ErrorActionPreference = 'Stop'
    $repo = 'BeagleSoftwareUK/beagle-cli'
    if ($env:BEAGLE_VERSION) {
        $base = "https://github.com/$repo/releases/download/$($env:BEAGLE_VERSION)"
    } else {
        $base = "https://github.com/$repo/releases/latest/download"
    }
    # For testing against a local copy of a release.
    if ($env:BEAGLE_RELEASE_URL) { $base = $env:BEAGLE_RELEASE_URL }

    $dir = $env:BEAGLE_INSTALL_DIR
    if (-not $dir) { $dir = Join-Path $env:LOCALAPPDATA 'Programs\beagle' }

    # Windows on ARM runs the amd64 build.
    $archive = 'beagle_windows_amd64.zip'
    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("beagle-" + [Guid]::NewGuid())
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "Downloading $archive"
        $ProgressPreference = 'SilentlyContinue'
        Invoke-WebRequest -UseBasicParsing "$base/$archive" -OutFile (Join-Path $tmp $archive)
        Invoke-WebRequest -UseBasicParsing "$base/checksums.txt" -OutFile (Join-Path $tmp 'checksums.txt')

        $want = $null
        foreach ($line in Get-Content (Join-Path $tmp 'checksums.txt')) {
            $parts = $line -split '\s+', 2
            if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $archive) { $want = $parts[0] }
        }
        if (-not $want) { throw "the release publishes no checksum for $archive" }
        $got = (Get-FileHash -Algorithm SHA256 (Join-Path $tmp $archive)).Hash
        if ($got -ne $want) { throw 'the download does not match its published checksum; nothing was installed' }

        Expand-Archive -Path (Join-Path $tmp $archive) -DestinationPath (Join-Path $tmp 'out')
        New-Item -ItemType Directory -Force -Path $dir | Out-Null
        $target = Join-Path $dir 'beagle.exe'
        $old = "$target.old"
        $new = "$target.new"
        # The new build goes beside the old one first, so that a copy that
        # fails leaves the installed beagle as it was.
        Copy-Item (Join-Path $tmp 'out\beagle.exe') $new -Force
        if (Test-Path $target) {
            if (Test-Path $old) {
                try { Remove-Item -Force $old } catch {
                    Remove-Item -Force $new -ErrorAction SilentlyContinue
                    throw "the previous version at $old cannot be replaced; close any other beagle that is still running and try again"
                }
            }
            # A running beagle.exe cannot be overwritten, but it can be renamed.
            Rename-Item $target 'beagle.exe.old'
        }
        try {
            Rename-Item $new 'beagle.exe'
        } catch {
            if (Test-Path $old) { Rename-Item $old 'beagle.exe' }
            throw
        }
    } finally {
        Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
    }

    $installed = & $target --version
    Write-Host "Installed $installed in $dir"

    # An account can have no Path of its own at all.
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    $folders = @("$userPath" -split ';' | Where-Object { $_ })
    if (-not ($folders -contains $dir)) {
        [Environment]::SetEnvironmentVariable('Path', (($folders + $dir) -join ';'), 'User')
        Write-Host "Added $dir to your PATH. Open a new terminal, then run: beagle login"
    } else {
        Write-Host 'Run: beagle login'
    }
}

Install-Beagle
