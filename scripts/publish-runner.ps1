<#
.SYNOPSIS
  Builds and pushes only the deploy runner image, ghcr.io/magdyelsayyad/mg-server-gate-runner.
  Takes the same options as publish.ps1 (for example -Version 1.2.0, -NoPush, -DryRun).
#>
& (Join-Path $PSScriptRoot 'publish.ps1') -Package runner @args
exit $LASTEXITCODE
