#Requires -Version 5.1
param(
    [Parameter(Mandatory = $true)][string]$OldPackage,
    [Parameter(Mandatory = $true)][string]$NewPackage
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false

function Assert([bool]$Condition, [string]$Message) {
    if (!$Condition) {
        throw $Message
    }
}

function Get-PackageVersion([string]$Package) {
    $build = Get-Content -LiteralPath (Join-Path $Package 'BUILD.txt') -TotalCount 1
    if ($build -notmatch '^Aboard ([^,]+), ') {
        throw 'Package BUILD.txt does not identify a full version.'
    }
    $Matches[1]
}

function Invoke-Installer([string]$Package) {
    & (Join-Path $Package 'install-windows.ps1')
}

function Expect-Rejection([string]$Package, [string]$Expected) {
    try {
        $null = Invoke-Installer $Package
    } catch {
        if ($_.Exception.Message -like "*$Expected*") {
            return
        }
        throw
    }
    throw "Installer should have rejected the operation with '$Expected'."
}

function Copy-Package([string]$Package, [string]$Name) {
    $copy = Join-Path $scratch $Name
    $null = New-Item -ItemType Directory -Path $copy
    Copy-Item -LiteralPath (Join-Path $Package 'aboard.exe'), (Join-Path $Package 'install-windows.ps1') -Destination $copy
    $copy
}

function Invoke-Client([string[]]$Arguments) {
    $output = & $installed @Arguments --json
    Assert ($LASTEXITCODE -eq 0) "CLI command '$($Arguments[0])' failed."
    ($output -join [Environment]::NewLine) | ConvertFrom-Json
}

function Assert-Installed([string]$Version, [string]$Hash) {
    $reported = @(& $installed --version)
    Assert ($LASTEXITCODE -eq 0 -and $reported.Count -eq 1 -and $reported[0] -ceq "aboard $Version") 'Installed full version differs.'
    Assert ((Get-FileHash -LiteralPath $installed).Hash -eq $Hash) 'Installed bytes differ from the selected package.'
}

function Assert-Daemon([string]$Version, [int]$PreviousPID) {
    $status = Invoke-Client @('daemon', 'status')
    Assert ($status.running -and $status.pid -gt 0 -and $status.pid -ne $PreviousPID -and
        $status.version -ceq $Version -and $status.open_sessions -eq 0) 'Delivery daemon did not restart on the expected full version.'
    $status
}

function New-LoopbackAddress {
    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    $listener.Start()
    try {
        "127.0.0.1:$($listener.LocalEndpoint.Port)"
    } finally {
        $listener.Stop()
    }
}

$OldPackage = (Resolve-Path -LiteralPath $OldPackage).ProviderPath
$NewPackage = (Resolve-Path -LiteralPath $NewPackage).ProviderPath
$oldVersion = Get-PackageVersion $OldPackage
$newVersion = Get-PackageVersion $NewPackage
Assert ($oldVersion -cne $newVersion -and ($oldVersion -split '\+')[0] -ceq ($newVersion -split '\+')[0]) 'Use distinct versions with the same base.'
$oldHash = (Get-FileHash -LiteralPath (Join-Path $OldPackage 'aboard.exe')).Hash
$newHash = (Get-FileHash -LiteralPath (Join-Path $NewPackage 'aboard.exe')).Hash
Assert ($oldHash -ne $newHash) 'Package executables must differ.'

$scratch = Join-Path ([IO.Path]::GetTempPath()) ('aboard-installer-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $scratch
$mainProfile = Join-Path $scratch 'profile'
$otherProfile = Join-Path $scratch 'neighbor-profile'
$saved = @{}
$names = @(
    'HOME', 'USERPROFILE', 'LOCALAPPDATA', 'APPDATA', 'TMP', 'TEMP', 'TMPDIR', 'CODEX_HOME',
    'CLAUDE_CONFIG_DIR', 'CLAUDE_ENV_FILE', 'ABOARD_HOME', 'ABOARD_INSTALL_DIR', 'ABOARD_LOCAL_ADDR',
    'ABOARD_NO_UPDATE_CHECK', 'ABOARD_EXIT_WITH_PID', 'HTTP_PROXY', 'HTTPS_PROXY', 'ALL_PROXY'
)
$names += @(Get-ChildItem Env: | Where-Object { $_.Name -match '^(ABOARD_|CLAUDE_|CODEX_)' } | Select-Object -ExpandProperty Name)
$installed = $null
try {
    foreach ($name in ($names | Sort-Object -Unique)) {
        $saved[$name] = [Environment]::GetEnvironmentVariable($name)
        [Environment]::SetEnvironmentVariable($name, $null)
    }
    $env:HOME = Join-Path $scratch 'home'
    $env:USERPROFILE = $env:HOME
    $env:LOCALAPPDATA = Join-Path $env:HOME 'Local'
    $env:APPDATA = Join-Path $env:HOME 'Roaming'
    $env:TEMP = Join-Path $scratch 'temp'
    $env:TMP = $env:TEMP
    $env:TMPDIR = $env:TEMP
    $env:CODEX_HOME = Join-Path $env:HOME 'codex'
    $env:CLAUDE_CONFIG_DIR = Join-Path $env:HOME 'claude'
    $env:ABOARD_HOME = $mainProfile
    $env:ABOARD_LOCAL_ADDR = New-LoopbackAddress
    $env:ABOARD_NO_UPDATE_CHECK = '1'
    $env:ABOARD_EXIT_WITH_PID = [string]$PID
    $null = New-Item -ItemType Directory -Path $env:LOCALAPPDATA, $env:APPDATA, $env:TEMP, $env:CLAUDE_CONFIG_DIR
    $settings = Join-Path $env:CLAUDE_CONFIG_DIR 'settings.json'
    [IO.File]::WriteAllText($settings, '{"hooks":{"Stop":[]}}')
    $settingsHash = (Get-FileHash -LiteralPath $settings).Hash
    $originalPath = $env:PATH
    $installed = Join-Path $env:LOCALAPPDATA 'Programs\Aboard\bin\aboard.exe'

    $null = Invoke-Installer $OldPackage
    Assert-Installed $oldVersion $oldHash
    Assert ((Invoke-Installer $OldPackage) -like '*already installed*') 'Repeating an installation should be a no-op.'
    Assert (!(Test-Path -LiteralPath $mainProfile)) 'The installer should leave a nonexistent profile untouched.'

    $damaged = Copy-Package $NewPackage 'damaged'
    $damagedExe = Join-Path $damaged 'aboard.exe'
    $bytes = [IO.File]::ReadAllBytes($damagedExe)
    $bytes[$bytes.Length - 1] = $bytes[$bytes.Length - 1] -bxor 1
    [IO.File]::WriteAllBytes($damagedExe, $bytes)
    Expect-Rejection $damaged 'SHA-256 mismatch'
    Copy-Item -LiteralPath (Join-Path $OldPackage 'aboard.exe') -Destination $damagedExe -Force
    Expect-Rejection $damaged 'SHA-256 mismatch'
    $wrongVersion = Copy-Package $NewPackage 'wrong-version'
    $script = Join-Path $wrongVersion 'install-windows.ps1'
    $template = [IO.File]::ReadAllText($script)
    [IO.File]::WriteAllText($script, $template.Replace($newVersion, $oldVersion))
    Expect-Rejection $wrongVersion 'version mismatch'
    Assert-Installed $oldVersion $oldHash

    $busy = [IO.File]::Open($installed, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
    try {
        Expect-Rejection $NewPackage 'in use'
    } finally {
        $busy.Dispose()
    }
    Assert-Installed $oldVersion $oldHash

    $env:ABOARD_HOME = $otherProfile
    $neighbor = Invoke-Client @('daemon', 'start')
    try {
        $env:ABOARD_HOME = $mainProfile
        Expect-Rejection $NewPackage 'in use'
        $env:ABOARD_HOME = $otherProfile
        $status = Invoke-Client @('daemon', 'status')
        Assert ($status.running -and $status.pid -eq $neighbor.pid -and $status.version -ceq $oldVersion) 'A neighboring daemon was interrupted.'
    } finally {
        $env:ABOARD_HOME = $otherProfile
        $null = Invoke-Client @('down')
        $env:ABOARD_HOME = $mainProfile
    }

    $server = Invoke-Client @('up')
    try {
        Assert ($server.started -and $server.pid -gt 0) 'The loopback server did not start.'
        Expect-Rejection $NewPackage 'in use'
        Assert ((Invoke-Client @('status')).server_running) 'The installer interrupted the loopback server.'
        Assert-Installed $oldVersion $oldHash
    } finally {
        $null = Invoke-Client @('down')
    }

    $idle = Invoke-Client @('daemon', 'start')
    # Fail the activation after the old daemon has stopped. Only the test copy
    # contains the injected interruption.
    $interrupted = Copy-Package $NewPackage 'interrupted'
    $script = Join-Path $interrupted 'install-windows.ps1'
    $template = [IO.File]::ReadAllText($script)
    $switchLine = '    Move-AboardFile $staging $destination ($null -ne $existing)'
    Assert ($template.Contains($switchLine)) 'The activation test could not find the switch.'
    $failureLine = "    throw 'Test interruption before switch'" + [Environment]::NewLine + $switchLine
    [IO.File]::WriteAllText($script, $template.Replace($switchLine, $failureLine))
    Expect-Rejection $interrupted 'Test interruption before switch'
    Assert-Installed $oldVersion $oldHash
    $restored = Assert-Daemon $oldVersion $idle.pid

    $null = Invoke-Installer $NewPackage
    Assert-Installed $newVersion $newHash
    $updated = Assert-Daemon $newVersion $restored.pid
    Assert ((Invoke-Installer $NewPackage) -like '*already installed*') 'The running build should be left in place.'
    Assert ((Invoke-Client @('daemon', 'status')).pid -eq $updated.pid) 'A repeat install restarted the daemon.'

    $null = Invoke-Installer $OldPackage
    Assert-Installed $oldVersion $oldHash
    $null = Assert-Daemon $oldVersion $updated.pid
    Assert ((Get-FileHash -LiteralPath $settings).Hash -eq $settingsHash) 'Agent settings changed.'
    Assert ($env:PATH -ceq $originalPath) 'Installation changed PATH.'

    $shared = Join-Path $scratch 'shared'
    $null = New-Item -ItemType Directory -Path $shared
    $acl = Get-Acl -LiteralPath $shared
    $everyone = [Security.Principal.SecurityIdentifier]::new('S-1-1-0')
    $modify = [Security.AccessControl.FileSystemAccessRule]::new($everyone, 'Modify',
        'ContainerInherit, ObjectInherit', 'None', 'Allow')
    $acl.AddAccessRule($modify)
    Set-Acl -LiteralPath $shared -AclObject $acl
    $env:ABOARD_INSTALL_DIR = $shared
    Expect-Rejection $NewPackage 'private installation directory'
    $env:ABOARD_INSTALL_DIR = Join-Path $shared 'unsafe-ancestor'
    Expect-Rejection $NewPackage 'private installation directory'
    Assert (!(Test-Path -LiteralPath $env:ABOARD_INSTALL_DIR)) 'The installer created a directory under an unsafe ancestor.'

    $env:ABOARD_INSTALL_DIR = Join-Path $scratch ("custom & [" + [char]0x0416 + ']')
    $null = Invoke-Installer $NewPackage
    $custom = Join-Path $env:ABOARD_INSTALL_DIR 'aboard.exe'
    Assert ((Get-FileHash -LiteralPath $custom).Hash -eq $newHash) 'The explicit installation directory was not used.'
    Assert-Installed $oldVersion $oldHash
    'W5 passed for offline installation, integrity, exact version, refusal, interruption, update, and rollback.'
} finally {
    try {
        if ($installed -and (Test-Path -LiteralPath $installed -PathType Leaf)) {
            foreach ($state in @($mainProfile, $otherProfile)) {
                if (Test-Path -LiteralPath $state -PathType Container) {
                    $env:ABOARD_HOME = $state
                    $null = Invoke-Client @('down')
                }
            }
        }
        Remove-Item -LiteralPath $scratch -Recurse -Force
    } finally {
        foreach ($name in $saved.Keys) {
            [Environment]::SetEnvironmentVariable($name, $saved[$name])
        }
    }
}
