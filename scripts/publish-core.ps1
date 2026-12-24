<#
.SYNOPSIS
  Builds and pushes only the core image, ghcr.io/magdyelsayyad/mg-server-gate.
  Takes the same options as publish.ps1 (for example -Version 1.2.0, -NoPush, -DryRun).
#>
& (Join-Path $PSScriptRoot 'publish.ps1') -Package core @args
exit $LASTEXITCODE
