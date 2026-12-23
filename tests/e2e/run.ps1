param([string]$Go = 'go', [switch]$AutoIndex)

$ErrorActionPreference = 'Stop'
$workspace = (Resolve-Path (Join-Path $PSScriptRoot '../..')).Path
$project = "ocipkg-smoke-$PID"
$compose = Join-Path $PSScriptRoot 'compose.yaml'
$output = Join-Path $workspace "bin/$project"

function Invoke-Compose {
    & docker compose -p $project -f $compose @args
    if ($LASTEXITCODE -ne 0) { throw "Docker Compose failed: $args" }
}

Push-Location $workspace
$oldOs, $oldArch, $oldCgo = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
$oldFixtures = $env:OCIPKG_E2E_DIR
try {
    $env:GOOS = 'linux'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    New-Item -ItemType Directory -Force -Path $output | Out-Null
    $env:OCIPKG_E2E_DIR = $output
    & $Go build -trimpath -o bin/gateway-linux ./cmd/gateway
    if ($LASTEXITCODE -ne 0) { throw 'Gateway build failed' }
    & $Go build -trimpath -o bin/ocipkg-linux ./cmd/ocipkg
    if ($LASTEXITCODE -ne 0) { throw 'Publisher build failed' }

    Invoke-Compose up -d registry
    Invoke-Compose run --rm apt sh /scripts/apt.sh build
    Invoke-Compose run --rm rpm sh /scripts/rpm.sh build

    if ($AutoIndex) {
        Invoke-Compose up -d gateway-auto
        $marker = Join-Path $output 'auto-ready'
        for ($i = 0; $i -lt 180 -and -not (Test-Path -LiteralPath $marker); $i++) {
            Start-Sleep -Seconds 1
        }
        if (-not (Test-Path -LiteralPath $marker)) { throw 'Automatic indexes were not refreshed in time' }
    } else {
        $yaml = @'
server:
  listen: "127.0.0.1:8080"
  tlsCertFile: /fixtures/gateway.crt
  tlsKeyFile: /fixtures/gateway.key
registries:
  test:
    endpoint: http://127.0.0.1:5000
repositories:
  debian:
    format: apt
    registry: test
    ociPath: smoke/debian
    access: basic
    basicUser: smoke
    passwordEnv: SMOKE_APT_PASSWORD
    snapshot: APT_DIGEST
  rocky:
    format: rpm
    registry: test
    ociPath: smoke/rocky
    access: basic
    basicUser: smoke
    passwordEnv: SMOKE_RPM_PASSWORD
    snapshot: RPM_DIGEST
'@
        $config = Join-Path $output 'gateway.yaml'
        Set-Content -LiteralPath $config -Value $yaml -Encoding utf8NoBOM
        $apt = Invoke-Compose run -T --rm apt /work/ocipkg-linux publish -config /fixtures/gateway.yaml -repo debian -dir /fixtures/deb | ConvertFrom-Json
        $rpm = Invoke-Compose run -T --rm rpm /work/ocipkg-linux publish -config /fixtures/gateway.yaml -repo rocky -dir /fixtures/rpm | ConvertFrom-Json
        Set-Content -LiteralPath $config -Value ($yaml.Replace('APT_DIGEST', $apt.digest).Replace('RPM_DIGEST', $rpm.digest)) -Encoding utf8NoBOM
        Invoke-Compose up -d gateway
    }
    Invoke-Compose run --rm apt sh /scripts/apt.sh install
    Invoke-Compose run --rm rpm sh /scripts/rpm.sh install
}
catch {
    & docker compose -p $project -f $compose logs --tail 50 gateway gateway-auto
    throw
}
finally {
    & docker compose -p $project -f $compose down
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $oldOs, $oldArch, $oldCgo
    $env:OCIPKG_E2E_DIR = $oldFixtures
    Pop-Location
}
