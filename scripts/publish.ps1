<#
.SYNOPSIS
  Builds the MG Server Gate images and pushes them to GHCR by hand (no GitHub Actions).

.DESCRIPTION
  Builds linux/amd64 and linux/arm64 images with docker buildx and pushes:
    core   ghcr.io/magdyelsayyad/mg-server-gate         :latest  :sha-<commit>  [:<version>]
    agent  ghcr.io/magdyelsayyad/mg-server-gate-agent   :latest  :sha-<commit>  [:<version>]
    runner ghcr.io/magdyelsayyad/mg-server-gate-runner  :latest  :sha-<commit>  [:<version>]  (what app deploys run in)

  Sign-in: if GHCR_TOKEN is set (a classic token with write:packages), the script signs
  in with it. Otherwise it uses your existing `docker login ghcr.io`, or asks for a token.
  The token is passed to docker on stdin, never on a command line.

.EXAMPLE
  .\scripts\publish.ps1                     # every package (core, agent, runner)
.EXAMPLE
  .\scripts\publish.ps1 -Package agent      # only the agent
.EXAMPLE
  .\scripts\publish.ps1 -Version 1.2.0      # also tag :1.2.0
.EXAMPLE
  .\scripts\publish.ps1 -DryRun             # print the commands, run nothing
.EXAMPLE
  .\scripts\publish.ps1 -NoPause            # close without waiting for Enter (CI)
#>
[CmdletBinding()]
param(
    [ValidateSet('all', 'both', 'core', 'agent', 'runner')]
    [string]$Package = 'all',

    # Extra version tag, for example 1.2.0 (a leading "v" is dropped).
    [string]$Version = '',

    [string]$Registry = 'ghcr.io',
    [string]$Owner = 'magdyelsayyad',
    [string]$Platforms = 'linux/amd64,linux/arm64',

    # Don't tag :latest (servers that follow :latest keep the old image).
    [switch]$NoLatest,
    # Build for every platform but don't push (checks that it builds).
    [switch]$NoPush,
    # Publish even with uncommitted changes.
    [switch]$AllowDirty,
    # Print the commands without running them.
    [switch]$DryRun,
    # Close right away instead of waiting for Enter (for CI or scripts).
    [switch]$NoPause
)

$ErrorActionPreference = 'Stop'
# E-Tech private fork uses scripts/build-etech.sh until a private release pipeline is approved.
throw 'Upstream publisher disabled in this fork. Use scripts/build-etech.sh to create local images.'
Set-StrictMode -Version Latest

$repo = Split-Path -Parent $PSScriptRoot
$coreImage = "$Registry/$Owner/mg-server-gate"
$agentImage = "$Registry/$Owner/mg-server-gate-agent"
$runnerImage = "$Registry/$Owner/mg-server-gate-runner"

function Write-Step([string]$text) { Write-Host "`n==> $text" -ForegroundColor Cyan }

function Invoke-Native {
    param([string]$Exe, [string[]]$Arguments)
    $shown = ($Arguments | ForEach-Object { if ($_ -match '\s') { "'$_'" } else { $_ } }) -join ' '
    Write-Host "  $Exe $shown" -ForegroundColor DarkGray
    if ($DryRun) { return }
    & $Exe @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Exe failed (exit code $LASTEXITCODE)" }
}

function Test-GhcrLogin {
    $dockerDir = if ($env:DOCKER_CONFIG) { $env:DOCKER_CONFIG } else { Join-Path $HOME '.docker' }
    $cfg = Join-Path $dockerDir 'config.json'
    if (-not (Test-Path $cfg)) { return $false }
    try {
        $json = Get-Content $cfg -Raw | ConvertFrom-Json
        if ($json.PSObject.Properties.Name -contains 'auths' -and
            $json.auths.PSObject.Properties.Name -contains $Registry) { return $true }
        # Credential helpers (Docker Desktop) keep the secret elsewhere but list the registry.
        if ($json.PSObject.Properties.Name -contains 'credHelpers' -and
            $json.credHelpers.PSObject.Properties.Name -contains $Registry) { return $true }
    } catch { }
    return $false
}

$failed = $false
Push-Location $repo
try {
    # ---- checks --------------------------------------------------------------
    Write-Step 'Checking tools'
    foreach ($tool in 'docker', 'git') {
        if (-not (Get-Command $tool -ErrorAction SilentlyContinue)) { throw "$tool is not installed or not on PATH." }
    }
    if (-not $DryRun) {
        docker info --format '{{.ServerVersion}}' *> $null
        if ($LASTEXITCODE -ne 0) { throw 'Docker is not running. Start Docker Desktop and try again.' }
        docker buildx version *> $null
        if ($LASTEXITCODE -ne 0) { throw 'docker buildx is missing. Update Docker Desktop.' }
    }

    $sha = (git rev-parse --short HEAD).Trim()
    if ($LASTEXITCODE -ne 0 -or -not $sha) { throw 'Not a git repository, or it has no commits yet.' }
    $dirty = git status --porcelain
    if ($dirty -and -not $AllowDirty) {
        throw "There are uncommitted changes, so the image would not match commit $sha.`nCommit them first, or pass -AllowDirty."
    }
    $buildVersion = if ($dirty) { "sha-$sha-dirty" } else { "sha-$sha" }
    $Version = $Version.Trim() -replace '^v', ''
    if ($Version -and $Version -notmatch '^[0-9A-Za-z][0-9A-Za-z._-]{0,127}$') { throw "-Version '$Version' is not a valid tag." }
    if ($Version) { $buildVersion = $Version }
    Write-Host "  commit $sha$(if ($dirty) { ' (with uncommitted changes)' }), version $buildVersion"

    # ---- multi-platform builder ---------------------------------------------
    if ($Platforms -match ',') {
        Write-Step 'Checking the buildx builder'
        $driver = if ($DryRun) { 'docker-container' } else { (docker buildx inspect 2>$null | Select-String '^Driver:\s*(\S+)').Matches.Groups[1].Value }
        if ($driver -ne 'docker-container') {
            Write-Host '  The current builder cannot build several platforms at once: creating one (only needed once).'
            docker buildx inspect mg-builder *> $null
            if ($LASTEXITCODE -eq 0 -and -not $DryRun) { Invoke-Native docker @('buildx', 'use', 'mg-builder') }
            else { Invoke-Native docker @('buildx', 'create', '--name', 'mg-builder', '--driver', 'docker-container', '--use') }
        }
    }

    # ---- sign in -------------------------------------------------------------
    if (-not $NoPush) {
        Write-Step "Signing in to $Registry"
        $token = $env:GHCR_TOKEN
        if (-not $token -and -not $DryRun -and -not (Test-GhcrLogin)) {
            Write-Host '  Not signed in. Paste a classic GitHub token with write:packages (input hidden).'
            $secure = Read-Host '  Token' -AsSecureString
            $token = [Runtime.InteropServices.Marshal]::PtrToStringBSTR([Runtime.InteropServices.Marshal]::SecureStringToBSTR($secure))
        }
        if ($token) {
            Write-Host "  docker login $Registry -u $Owner --password-stdin" -ForegroundColor DarkGray
            if (-not $DryRun) {
                $token | docker login $Registry -u $Owner --password-stdin
                if ($LASTEXITCODE -ne 0) { throw "Sign-in to $Registry failed: check the token and that it has write:packages." }
            }
            $token = $null
        } else {
            Write-Host "  Using the existing sign-in for $Registry."
        }
    }

    # ---- build and push ------------------------------------------------------
    $targets = switch ($Package) {
        'core' { @(@{ Name = 'core'; Image = $coreImage }) }
        'agent' { @(@{ Name = 'agent'; Image = $agentImage }) }
        'runner' { @(@{ Name = 'runner'; Image = $runnerImage }) }
        'both' { @(@{ Name = 'core'; Image = $coreImage }, @{ Name = 'agent'; Image = $agentImage }) }
        default { @(@{ Name = 'core'; Image = $coreImage }, @{ Name = 'agent'; Image = $agentImage }, @{ Name = 'runner'; Image = $runnerImage }) }
    }
    $published = @()
    foreach ($t in $targets) {
        Write-Step "Building $($t.Image) ($Platforms)"
        $tags = @("$($t.Image):sha-$sha")
        if (-not $NoLatest) { $tags += "$($t.Image):latest" }
        if ($Version) { $tags += "$($t.Image):$Version" }
        $buildArgs = @('buildx', 'build', '--platform', $Platforms, '--target', $t.Name,
            '--build-arg', "VERSION=$buildVersion",
            '--build-arg', "IMAGE=${coreImage}:latest",
            '--build-arg', "AGENT_IMAGE=${agentImage}:latest",
            '--label', "org.opencontainers.image.revision=$((git rev-parse HEAD).Trim())",
            '--label', 'org.opencontainers.image.source=https://github.com/MagdyElsayyad/mg-server-manager')
        foreach ($tag in $tags) { $buildArgs += @('-t', $tag) }
        $buildArgs += if ($NoPush) { @() } else { @('--push') }
        $buildArgs += '.'
        Invoke-Native docker $buildArgs
        $published += $tags
    }

    # ---- done ----------------------------------------------------------------
    Write-Step ($(if ($DryRun) { 'Dry run: nothing was built' } elseif ($NoPush) { 'Built (not pushed)' } else { 'Published' }))
    $published | ForEach-Object { Write-Host "  $_" }
    if (-not $NoPush -and -not $DryRun) {
        Write-Host "`nIf this is the first push of a package, make it public once, or servers get 'unauthorized':"
        Write-Host "  https://github.com/$Owner`?tab=packages -> package -> Package settings -> Change visibility -> Public"
        Write-Host "`nUpdate a server:"
        Write-Host '  core:   cd /opt/mg-server-gate && sudo docker compose pull && sudo docker compose up -d'
        Write-Host '  agent:  cd /opt/mg-server-gate-agent && sudo docker compose pull && sudo docker compose up -d'
    }
} catch {
    $failed = $true
    Write-Host "`nFAILED: $($_.Exception.Message)" -ForegroundColor Red
} finally {
    Pop-Location
    # Keep the window open when the script was started by double-click or
    # "Run with PowerShell", so the result can be read before it closes.
    if (-not $NoPause -and $Host.Name -eq 'ConsoleHost' -and [Environment]::UserInteractive -and -not [Console]::IsInputRedirected) {
        Write-Host ""
        [void](Read-Host $(if ($failed) { 'Publishing failed. Press Enter to close' } else { 'Done. Press Enter to close' }))
    }
}
exit $(if ($failed) { 1 } else { 0 })
