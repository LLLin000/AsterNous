$ErrorActionPreference = "Continue"
$env:GOPROXY = "https://proxy.golang.org,direct"
$env:GIT_TERMINAL_PROMPT = "0"
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$evidence = Join-Path (Split-Path -Parent (Split-Path -Parent $root)) "evidence\harness-deps.txt"
New-Item -ItemType Directory -Force -Path (Split-Path -Parent $evidence) | Out-Null

function Probe-Candidate {
    param(
        [string]$Slug,
        [string]$Module,
        [string]$ImportPkg,
        [string]$ExtraMod = ""
    )
    $dir = Join-Path $root $Slug
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    Set-Content -Path (Join-Path $dir "go.mod") -Value "module harness-probe-$Slug`n`ngo 1.26`n" -Encoding UTF8
    $mainGo = @"
package main

import (
	"fmt"
	_ "$ImportPkg"
)

func main() {
	fmt.Println("$Slug")
}
"@
    Set-Content -Path (Join-Path $dir "main.go") -Value $mainGo -Encoding UTF8

    Add-Content -Path $evidence -Value "`n============================================================"
    Add-Content -Path $evidence -Value "CANDIDATE: $Slug ($Module | import=$ImportPkg)"
    Add-Content -Path $evidence -Value "============================================================"

    Push-Location $dir
    $getOut = & go get "$Module@latest" 2>&1
    $getExit = $LASTEXITCODE
    Add-Content -Path $evidence -Value "go get $Module@latest (exit=$getExit):"
    Add-Content -Path $evidence -Value ($getOut | Out-String)

    if ($ExtraMod -ne "") {
        $extraOut = & go get "$ExtraMod@latest" 2>&1
        Add-Content -Path $evidence -Value "go get $ExtraMod@latest (exit=$LASTEXITCODE):"
        Add-Content -Path $evidence -Value ($extraOut | Out-String)
    }

    $tidyOut = & go mod tidy 2>&1
    if ($LASTEXITCODE -ne 0) {
        Add-Content -Path $evidence -Value "go mod tidy FAILED (exit=$LASTEXITCODE):"
        Add-Content -Path $evidence -Value ($tidyOut | Out-String)
    }

    $ver = & go list -m -f '{{.Version}}' $Module 2>&1
    $modDir = (& go list -m -f '{{.Dir}}' $Module 2>&1 | Select-Object -First 1)
    Add-Content -Path $evidence -Value "ResolvedVersion: $ver"
    Add-Content -Path $evidence -Value "ModuleDir: $modDir"

    if ($modDir -and (Test-Path $modDir)) {
        $lic = Get-ChildItem -Path $modDir -Filter "LICENSE*" -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($lic) {
            $firstLines = (Get-Content $lic.FullName -TotalCount 5) -join " | "
            Add-Content -Path $evidence -Value "LicenseFile: $($lic.Name) -> $firstLines"
        } else {
            Add-Content -Path $evidence -Value "LicenseFile: NOT_FOUND_IN_ROOT"
        }
    }

    $allMods = & go list -m all 2>&1
    $modCount = ($allMods | Measure-Object -Line).Lines - 1
    Add-Content -Path $evidence -Value "TransitiveModuleCount: $modCount"

    $cgoDeps = & go list -deps -f '{{if .CgoFiles}}{{.ImportPath}}{{end}}' . 2>&1 | Where-Object { $_ -ne "" -and $_ -notmatch "^go:" }
    Add-Content -Path $evidence -Value "CgoPackagesCount: $(($cgoDeps | Measure-Object).Count)"
    if ($cgoDeps) {
        Add-Content -Path $evidence -Value ("CgoPackages: " + ($cgoDeps -join ", "))
    }

    $env:CGO_ENABLED = "0"
    $env:GOOS = "linux"
    $env:GOARCH = "arm64"
    $outBin = Join-Path $dir "probe-arm64"
    $buildOut = & go build -o $outBin . 2>&1
    $buildExit = $LASTEXITCODE
    Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue

    if ($buildExit -eq 0 -and (Test-Path $outBin)) {
        $sz = (Get-Item $outBin).Length
        Add-Content -Path $evidence -Value "ARM64_CGO0_Build: OK (size=$sz bytes)"
        Remove-Item $outBin -Force -ErrorAction SilentlyContinue
    } else {
        Add-Content -Path $evidence -Value "ARM64_CGO0_Build: FAILED (exit=$buildExit)"
        Add-Content -Path $evidence -Value ($buildOut | Out-String)
    }

    $docOut = & go doc $ImportPkg 2>&1 | Select-Object -First 45
    Add-Content -Path $evidence -Value "--- go doc $ImportPkg (head 45 lines) ---"
    Add-Content -Path $evidence -Value ($docOut | Out-String)
    Pop-Location
}

Set-Content -Path $evidence -Value "AsterLab G1 Harness Candidate Probe - $(Get-Date -Format o)" -Encoding UTF8

# Baseline
Push-Location (Join-Path $root "baseline")
$env:CGO_ENABLED = "0"
$env:GOOS = "linux"
$env:GOARCH = "arm64"
$baseBin = Join-Path $root "baseline\probe-arm64"
& go build -o $baseBin . 2>&1 | Out-Null
$baseSize = if (Test-Path $baseBin) { (Get-Item $baseBin).Length } else { 0 }
Remove-Item $baseBin -Force -ErrorAction SilentlyContinue
Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
Pop-Location
Add-Content -Path $evidence -Value "BASELINE_ARM64_SIZE: $baseSize bytes"

Probe-Candidate -Slug "looprig"   -Module "github.com/looprig/harness"              -ImportPkg "github.com/looprig/harness/pkg/loop" -ExtraMod "github.com/looprig/storage"
Probe-Candidate -Slug "eino"      -Module "github.com/cloudwego/eino"               -ImportPkg "github.com/cloudwego/eino/adk"
Probe-Candidate -Slug "sausheong" -Module "github.com/sausheong/harness"            -ImportPkg "github.com/sausheong/harness/runtime"
Probe-Candidate -Slug "scitrera"  -Module "github.com/scitrera/agent-harness-go"    -ImportPkg "github.com/scitrera/agent-harness-go/pkg/harness"
Probe-Candidate -Slug "ms-maf"    -Module "github.com/microsoft/agent-framework-go" -ImportPkg "github.com/microsoft/agent-framework-go/agent"
Probe-Candidate -Slug "go-ai"     -Module "github.com/digitallysavvy/go-ai"         -ImportPkg "github.com/digitallysavvy/go-ai/pkg/ai"
Probe-Candidate -Slug "adk-go"    -Module "google.golang.org/adk/v2"                -ImportPkg "google.golang.org/adk/v2/agent"

Write-Host "PROBES_DONE"
