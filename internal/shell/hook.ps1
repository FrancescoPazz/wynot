# wynot: remembers when commands work, so it can tell what broke them.
if (-not (Test-Path Variable:global:__wynot)) {
  $global:__wynot = @{ prompt = $function:prompt; id = Get-History -Count 1 | ForEach-Object Id }
  function global:prompt {
    $ok = $?; $code = $global:LASTEXITCODE
    Set-StrictMode -Off
    $last = Get-History -Count 1
    if ($last -and $last.Id -ne $global:__wynot.id) {
      $global:__wynot.id = $last.Id
      if ($last.ExecutionStatus -ne 'Stopped' -and $PWD.Provider.Name -eq 'FileSystem') { # Ctrl-C, or not in a directory
        $exit = if ($ok) { 0 } elseif ($code) { $code } else { 1 }
        $shell = if ($PSVersionTable.PSEdition -eq 'Core') { 'pwsh' } else { 'powershell' }
        # As base64, because of the quotes.
        $line = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($last.CommandLine))
        # With &, PowerShell would throw away what wynot prints here.
        try {
          $start = New-Object Diagnostics.ProcessStartInfo @WYNOT@, "hook $exit $shell $line"
          $start.UseShellExecute = $false
          $start.WorkingDirectory = $PWD.ProviderPath
          [Diagnostics.Process]::Start($start).WaitForExit()
        } catch {}
      }
    }
    # Prompts such as Starship show $?, so leave it as it was.
    if (-not $ok) { Write-Error 'x' -ErrorAction Ignore }
    & $global:__wynot.prompt
  }
}
