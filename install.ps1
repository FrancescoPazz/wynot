# Installs the latest release of wynot for you alone, in $env:WYNOT_BIN or in
# %LOCALAPPDATA%\Programs\wynot, which it adds to your Path.
# usage: powershell -c "irm https://raw.githubusercontent.com/FrancescoPazz/wynot/main/install.ps1 | iex"
& {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue' # showing it makes downloads slow in version 5.1

  $base = if ($env:WYNOT_URL) { $env:WYNOT_URL } else { 'https://github.com/FrancescoPazz/wynot/releases/latest/download' }
  $bin = if ($env:WYNOT_BIN) { $env:WYNOT_BIN } else { "$env:LOCALAPPDATA\Programs\wynot" }
  $arch = switch -Regex ("$env:PROCESSOR_ARCHITECTURE $env:PROCESSOR_ARCHITEW6432") {
    'ARM64' { 'arm64'; break }
    'AMD64' { 'amd64'; break }
    default { throw "install: there is no release for $_" }
  }
  $file = "wynot_windows_$arch.zip"

  $tmp = Join-Path ([IO.Path]::GetTempPath()) "wynot-install-$([guid]::NewGuid())"
  [void][IO.Directory]::CreateDirectory($tmp)
  try {
    $web = New-Object Net.WebClient
    $web.DownloadFile("$base/$file", "$tmp\$file")
    $sums = $web.DownloadString("$base/checksums.txt")
    $want = if ($sums -match "(?m)^([0-9a-f]{64})  $([regex]::Escape($file))\r?$") { $Matches[1] }
    $got = [BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash([IO.File]::ReadAllBytes("$tmp\$file"))) -replace '-'
    if ($want -ne $got) { throw 'install: the download is damaged: checksum mismatch' }

    Add-Type -AssemblyName System.IO.Compression.FileSystem
    # Not with ExtractToDirectory, which opens the new file twice. A virus scanner can be there in between.
    [void][IO.Directory]::CreateDirectory("$tmp\new")
    $zip = [IO.Compression.ZipFile]::OpenRead("$tmp\$file")
    $out = [IO.File]::Create("$tmp\new\wynot.exe")
    try { $zip.GetEntry('wynot.exe').Open().CopyTo($out) } finally { $out.Dispose(); $zip.Dispose() }
    $version = & "$tmp\new\wynot.exe" --version # before the old one is touched
    [void][IO.Directory]::CreateDirectory($bin)
    # A program that is running cannot be replaced, but it can be renamed.
    $old = "$bin\wynot-$([guid]::NewGuid()).old"
    if (Test-Path -LiteralPath "$bin\wynot.exe") { [IO.File]::Move("$bin\wynot.exe", $old) }
    try {
      # Not moved, because a virus scanner can hold a new file for a moment.
      [IO.File]::Copy("$tmp\new\wynot.exe", "$bin\wynot.exe")
    } catch {
      [IO.File]::Delete("$bin\wynot.exe")
      if (Test-Path -LiteralPath $old) { [IO.File]::Move($old, "$bin\wynot.exe") }
      throw
    }
    Get-ChildItem -LiteralPath $bin -Filter 'wynot-*.old' | Remove-Item -ErrorAction SilentlyContinue
  } finally {
    for ($i = 0; $i -lt 50 -and (Test-Path -LiteralPath $tmp); $i++) {
      try { [IO.Directory]::Delete($tmp, $true) } catch { Start-Sleep -Milliseconds 100 }
    }
  }
  "Installed $version in $bin"

  if (-not $env:WYNOT_BIN) {
    # Not with SetEnvironmentVariable, which would replace things like %USERPROFILE% in it.
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    $path = @($key.GetValue('Path', '', 'DoNotExpandEnvironmentNames') -split ';' -ne '')
    if ($path -notcontains $bin) {
      $key.SetValue('Path', ($path + $bin) -join ';', 'ExpandString')
      [Environment]::SetEnvironmentVariable('wynot-none', $null, 'User') # there is no such thing, but this tells Windows to read the Path again
      'Open a new terminal to use it.'
    }
    if (($env:Path -split ';') -notcontains $bin) { $env:Path += ";$bin" }
  }
}
