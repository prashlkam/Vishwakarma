# Installs Vishwakarma for the current user, along with Terraform if there is none.
# Running it again updates to the latest version.
#
#   irm https://github.com/prashlkam/Vishwakarma/releases/latest/download/install.ps1 | iex
#
# Settings, as environment variables:
#   VISHWAKARMA_VERSION         a version such as 0.1.0 (default: the latest)
#   VISHWAKARMA_BIN_DIR         where the program goes (default: %LOCALAPPDATA%\Programs\Vishwakarma)
#   VISHWAKARMA_NO_MODIFY_PATH  set to 1 to leave the PATH alone
#   VISHWAKARMA_DOWNLOAD_URL    another place to download from, such as a mirror

# In a block of its own, so that nothing is left behind in the user's session.
& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue' # drawing it makes downloads many times slower
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    # A 32-bit PowerShell reports the real processor in the second variable.
    $cpu = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    $arch = switch ($cpu) {
        'AMD64' { 'amd64' }
        'ARM64' { 'arm64' }
        default { throw "There is no build for $cpu." }
    }

    $releases = 'https://github.com/prashlkam/Vishwakarma/releases'
    $url = if ($env:VISHWAKARMA_DOWNLOAD_URL) { $env:VISHWAKARMA_DOWNLOAD_URL.TrimEnd('/') }
    elseif ($env:VISHWAKARMA_VERSION) { "$releases/download/v$($env:VISHWAKARMA_VERSION -replace '^v', '')" }
    else { "$releases/latest/download" }

    $bin = if ($env:VISHWAKARMA_BIN_DIR) { $env:VISHWAKARMA_BIN_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\Vishwakarma' }
    $bin = (New-Item -ItemType Directory -Force $bin).FullName
    $program = Join-Path $bin 'vishwakarma.exe'
    $name = "vishwakarma_windows_$arch.exe"
    $tmp = Join-Path ([IO.Path]::GetTempPath()) "vishwakarma-$([Guid]::NewGuid())"
    New-Item -ItemType Directory $tmp | Out-Null
    try {
        Write-Host "Downloading $name"
        Invoke-WebRequest -UseBasicParsing "$url/$name" -OutFile "$tmp\$name"
        Invoke-WebRequest -UseBasicParsing "$url/checksums.txt" -OutFile "$tmp\checksums.txt"
        $want = Get-Content "$tmp\checksums.txt" | ForEach-Object {
            $sum, $file = $_ -split '\s+\*?', 2
            if ($file -eq $name) { $sum }
        }
        if (-not $want) { throw "checksums.txt does not list $name." }
        if ((Get-FileHash "$tmp\$name" -Algorithm SHA256).Hash -ne $want) { throw 'The download is damaged: its checksum is wrong.' }

        # Windows does not replace a program while it runs, but does rename it.
        if (Test-Path $program) {
            Remove-Item "$program.old" -Force -ErrorAction SilentlyContinue
            Move-Item $program "$program.old" -Force
        }
        Move-Item "$tmp\$name" $program
        Remove-Item "$program.old" -Force -ErrorAction SilentlyContinue
    }
    finally {
        Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }
    Write-Host "Installed $(& $program version) in $bin"

    & $program setup
    if ($LASTEXITCODE -ne 0) { Write-Host 'Terraform could not be set up now. Vishwakarma will try again when you start it.' }

    if (($env:Path -split ';') -notcontains $bin) {
        if ($env:VISHWAKARMA_NO_MODIFY_PATH -eq '1') {
            Write-Host "$bin is not on your PATH."
        }
        else {
            # Read unexpanded, so that entries such as %USERPROFILE%\bin stay as they are.
            $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
            $path = $key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
            if (($path -split ';') -notcontains $bin) {
                $key.SetValue('Path', (@($bin, $path) | Where-Object { $_ }) -join ';', 'ExpandString')
                # Setting any variable this way tells running programs to read them again.
                [Environment]::SetEnvironmentVariable('VISHWAKARMA_INSTALLER', $null, 'User')
            }
            $key.Close()
            $env:Path = "$bin;$env:Path"
            Write-Host "Added $bin to your PATH"
        }
    }
    $global:LASTEXITCODE = 0
    Write-Host "`nDone. Go to the folder for your Terraform files, and run:`n`n  vishwakarma`n"
}
