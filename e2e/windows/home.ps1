# A PC that gets Lunafold from source, as docs/guide/early-version.md says, on a machine of GitHub that is thrown away.
#   user      a new ordinary user whose name has a space, in Windows PowerShell 5.1 with the policy of a new PC
#   person    the user who is signed in, without the rights of an administrator, in PowerShell 7; then once more in an elevated window
#   admin     a new user with the rights of an administrator and UAC: first in an elevated window, then in an ordinary one
#   round <name>   what the two call
param([string]$What, [string]$Arg = '')
$ErrorActionPreference = 'Stop'
$work = 'C:\lunafold-tests'
$pf = 'C:\Program Files'
function Took($from) { "$([int]((Get-Date) - $from).TotalSeconds) s" }

function Facts {
    $v = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion'
    "Windows: $((Get-CimInstance Win32_OperatingSystem).Caption) $($v.DisplayVersion), build $($v.CurrentBuild).$($v.UBR), $env:NUMBER_OF_PROCESSORS cores"
    "Smart App Control: $((Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\CI\Policy' -ErrorAction SilentlyContinue).VerifiedAndReputablePolicyState)"
    "Long paths: $((Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\FileSystem').LongPathsEnabled); git: $(git config --system core.longpaths) autocrlf $(git config --system core.autocrlf)"
    "Policies in 5.1: $(powershell.exe -NoProfile -Command 'Get-ExecutionPolicy -List | ForEach-Object { $_.Scope.ToString() + [char]61 + $_.ExecutionPolicy }')"
    "UAC: $((Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System').EnableLUA)"
}

function Prepare {
    New-Item -ItemType Directory -Force "$work\out" | Out-Null
    Copy-Item $PSCommandPath "$work\home.ps1"
    Facts
    Set-Content "$work\path.txt" $env:PATH
    Set-Content "$work\node.txt" (Get-Command node).Source
    $goHere = Split-Path (Get-Command go).Source
    $nodeHere = Split-Path (Get-Command node).Source

    "---- the tools, as winget has them"
    $from = Get-Date
    if ($What -ne 'admin') { try {
        "winget $(winget --version)"
        foreach ($id in 'Git.Git', 'GoLang.Go', 'OpenJS.NodeJS.LTS') {
            $one = Get-Date
            $said = winget install --id $id --exact --source winget --silent --accept-package-agreements --accept-source-agreements --disable-interactivity 2>&1
            "$id ended with $LASTEXITCODE after $(Took $one): $(($said | Where-Object { $_ -match '[a-z]{4}' } | Select-Object -Last 4) -join ' | ')"
        }
    } catch { "winget: $_" } }
    "the tools took $(Took $from)"
    $go = if (Test-Path "$pf\Go\bin\go.exe") { "$pf\Go\bin" } else { 'winget gave no Go'; $goHere }
    $nd = if (Test-Path "$pf\nodejs\node.exe") { "$pf\nodejs" } else { 'winget gave no Node'; $nodeHere }
    $clean = @("$env:SystemRoot\System32", $env:SystemRoot, "$env:SystemRoot\System32\Wbem", "$env:SystemRoot\System32\WindowsPowerShell\v1.0", "$pf\PowerShell\7", "$pf\Git\cmd", $go[-1], $nd[-1])
    if ($go -is [string]) { $clean[6] = $go }
    if ($nd -is [string]) { $clean[7] = $nd }
    Set-Content "$work\clean.txt" ($clean -join ';')
    & "$($clean[6])\go.exe" version
    "node $(& "$($clean[7])\node.exe" --version), npm $(& "$($clean[7])\npm.cmd" --version), $(git --version)"

    "---- what the test needs of its own"
    $from = Get-Date
    $here = $PWD.Path
    $all = @(
        @{ d = 'router'; more = @() }, @{ d = 'e2e'; more = @() }, @{ d = 'setup'; more = @('--ignore-scripts') }
    ) | ForEach-Object -ThrottleLimit 3 -Parallel {
        Set-Location $using:here
        $more = $_.more
        $said = npm ci --prefix $_.d --no-audit --no-fund @more 2>&1
        "npm ci in $($_.d) ended with $LASTEXITCODE"
        if ($LASTEXITCODE) { $said | Select-Object -Last 20 }
    }
    $all
    & .\tools\windows\tests.ps1 day-build
    "that took $(Took $from)"
    Set-Location $here

    # The code is not public yet: a copy of it in one commit stands for the address at GitHub.
    $one = git -c user.name=t -c user.email=t@example.com commit-tree 'HEAD^{tree}' -m copy
    git update-ref refs/heads/copy $one
    git bundle create "$work\lunafold.bundle" refs/heads/copy 2>&1 | Out-Null
    "the bundle: $([int]((Get-Item "$work\lunafold.bundle").Length / 1MB)) MB"

    # As on a new PC: no long paths, a virus scan that looks everywhere, no Developer Mode.
    Set-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\FileSystem' LongPathsEnabled 0
    git config --system --unset-all core.longpaths
    git config --system core.autocrlf true
    reg add HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock /v AllowDevelopmentWithoutDevLicense /t REG_DWORD /d 0 /f | Out-Null
    try {
        Set-MpPreference -DisableRealtimeMonitoring $false -DisableArchiveScanning $false -DisableBehaviorMonitoring $false -DisableIOAVProtection $false
        foreach ($p in (Get-MpPreference).ExclusionPath) { Remove-MpPreference -ExclusionPath $p }
        Start-Sleep 3
        $s = Get-MpComputerStatus
        "Defender: service $($s.AMServiceEnabled), real time $($s.RealTimeProtectionEnabled), left out: $((Get-MpPreference).ExclusionPath -join ',')"
    } catch { "Defender: $_" }
    Facts
}

# The variables of the user it runs as: it was started with those of the administrator.
function OwnFolders {
    Get-ChildItem env: | Where-Object Name -Match '^(GITHUB|RUNNER|ACTIONS|GO|npm|WRANGLER)_?' | ForEach-Object { Remove-Item "env:$($_.Name)" }
    $sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $env:USERPROFILE = (Get-ItemProperty "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\$sid").ProfileImagePath
    $env:APPDATA = "$env:USERPROFILE\AppData\Roaming"
    $env:LOCALAPPDATA = "$env:USERPROFILE\AppData\Local"
    $env:USERNAME = [Environment]::UserName
    $env:HOMEDRIVE = Split-Path -Qualifier $env:USERPROFILE
    $env:HOMEPATH = Split-Path -NoQualifier $env:USERPROFILE
    $env:TEMP = $env:TMP = "$env:LOCALAPPDATA\Temp"
    New-Item -ItemType Directory -Force $env:TEMP | Out-Null
}

# What the person types, in the shell named by $shell.
$lines = @'
$t = Get-Date
"PowerShell $($PSVersionTable.PSVersion), policy $(Get-ExecutionPolicy), in $PWD"
git clone -q -b copy C:\lunafold-tests\lunafold.bundle lunafold
cd lunafold
"the clone: $([int]((Get-Date) - $t).TotalSeconds) s"
$t = Get-Date
node setup/scripts/from-source.mjs
"from-source.mjs ended with $LASTEXITCODE after $([int]((Get-Date) - $t).TotalSeconds) s"
git status --porcelain
"---- what setup gets from this shell"
node -e "console.log(process.argv.slice(1))" join --dev "$PWD"
"---- init, dry"
node setup/dist/cli.js init --dev "$PWD" --folder ~/dev/my-app --dry-run
"init ended with $LASTEXITCODE"
"---- the later lines of the guide: npx, and npx.cmd"
npx --version
npx.cmd --version
'@

function Round([string]$name) {
    OwnFolders
    $home2 = $env:USERPROFILE
    $clean = Get-Content "$work\clean.txt"
    $out = "$work\out\home-$name"
    whoami /groups | Select-String 'S-1-16-'
    if ($name -like 'admin-*') {
        whoami /groups | Select-String 'S-1-5-32-544'
        if ($name -eq 'admin-elevated') { $env:LUNAFOLD_HOME_PASSWORD = Get-Content "$work\password.txt" }
        # The clone of the elevated window is used again in the ordinary one.
        if (-not (Test-Path "$home2\lunafold")) { $env:PATH = $clean; git clone -q -b copy "$work\lunafold.bundle" "$home2\lunafold" 2>&1 | ForEach-Object { "$_" } }
        "the clone belongs to $((Get-Acl "$home2\lunafold").Owner)"
        foreach ($d in 'dev', '.lunafold') { if (Test-Path "$home2\$d") { Rename-Item "$home2\$d" "$d-before" } }
    } elseif ($name -ne 'elevated') {
        $env:PATH = $clean
        Set-Location $home2
        $shell, $policy = if ($name -eq 'user') { 'powershell.exe', 'Restricted' } else { 'pwsh.exe', 'RemoteSigned' }
        & $shell -NoProfile -ExecutionPolicy $policy -InputFormat Text -OutputFormat Text -EncodedCommand ([Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($lines))) 2>&1 | ForEach-Object { "$_" }
        "---- programs in the folder: signature, whether it needs the C++ runtime that a new PC lacks"
        Get-ChildItem "$home2\lunafold" -Recurse -Force -Include *.node, *.exe, *.dll -File | ForEach-Object {
            $vc = [Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($_.FullName)) -match 'VCRUNTIME140|MSVCP140'
            "$((Get-AuthenticodeSignature $_.FullName).Status) needs-runtime=$vc $($_.FullName.Substring($home2.Length))"
        }
        $files = Get-ChildItem "$home2\lunafold" -Recurse -Force -File
        $longest = $files | Sort-Object { $_.FullName.Length } -Descending | Select-Object -First 1
        "$($files.Count) files, $([int](($files | Measure-Object Length -Sum).Sum / 1MB)) MB, the longest path has $($longest.FullName.Length) letters: $($longest.FullName)"
    }
    $env:PATH = Get-Content "$work\path.txt"
    $env:LUNAFOLD_TEST_THROWAWAY = '1'
    $env:LUNAFOLD_E2E_BIN_DIR = "$work\day\bin"
    $env:LUNAFOLD_E2E_STATE_DIR = "$out\runs"
    $env:LUNAFOLD_E2E_REQUIRE_SCENARIOS = '1'
    $env:LUNAFOLD_HOME_CLONE = "$home2\lunafold"
    $env:LUNAFOLD_HOME_PATH = $clean
    $env:LUNAFOLD_HOME_ROUND = $name
    $env:CI = 'true'
    Set-Location "$work\day\src\e2e"
    & (Get-Content "$work\node.txt") node_modules\vitest\vitest.mjs run --config windows\vitest.config.ts windows/home.test.ts --bail 0 2>&1 | ForEach-Object { "$_" }
    "the test ended with $LASTEXITCODE"
}

function Shown([string]$name) {
    $out = "$work\out\home-$name"
    "======== $name"
    foreach ($f in 'round.txt', 'error.txt') { if (Test-Path "$out\$f") { Get-Content "$out\$f" -Encoding utf8 } }
    if (-not (Select-String "$out\round.txt" -Pattern 'the test ended with 0' -Quiet -ErrorAction SilentlyContinue)) { $script:red = 1 }
}

function WaitFor([string]$name, $child, [int]$minutes) {
    $end = (Get-Date).AddMinutes($minutes)
    while (-not (Test-Path "$work\out\home-$name\done") -and (Get-Date) -lt $end -and -not ($child -and $child.HasExited)) { Start-Sleep 2 }
    if (-not (Test-Path "$work\out\home-$name\done")) { "the round $name did not end"; if ($child -and -not $child.HasExited) { taskkill /T /F /PID $child.Id | Out-Null } }
}

$red = 0
switch ($What) {
    'user' {
        Prepare
        $user = 'Ana Person'
        $password = 'aA1!' + [Convert]::ToBase64String([Security.Cryptography.RandomNumberGenerator]::GetBytes(7)).Substring(0, 10)
        net user $user $password /add | Out-Null
        New-Item -ItemType Directory -Force "$work\out\home-user" | Out-Null
        icacls $work /grant "${user}:(OI)(CI)RX" /Q | Out-Null
        icacls "$work\out\home-user" /grant "${user}:(OI)(CI)M" /Q | Out-Null
        $who = [pscredential]::new("$env:COMPUTERNAME\$user", (ConvertTo-SecureString $password -AsPlainText -Force))
        $child = Start-Process (Get-Process -Id $PID).Path -Credential $who -LoadUserProfile -WorkingDirectory $work -PassThru -ArgumentList "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File $work\home.ps1 round user"
        WaitFor 'user' $child 30
        Shown 'user'
    }
    'person' {
        Prepare
        New-Item -ItemType Directory -Force "$work\out\home-person", "$work\out\home-elevated" | Out-Null
        $me = [Security.Principal.WindowsIdentity]::GetCurrent().Name
        Register-ScheduledTask 'a-pc-at-home' -Force `
            -Action (New-ScheduledTaskAction -Execute (Get-Process -Id $PID).Path -WorkingDirectory $work -Argument "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File $work\home.ps1 round person") `
            -Principal (New-ScheduledTaskPrincipal -UserId $me -LogonType Interactive -RunLevel Limited) `
            -Settings (New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -Priority 4 -ExecutionTimeLimit (New-TimeSpan -Hours 1)) | Out-Null
        Start-ScheduledTask 'a-pc-at-home'
        WaitFor 'person' $null 26
        Shown 'person'
        if (Test-Path "$HOME\dev") { Rename-Item "$HOME\dev" 'dev-of-the-person' }
        $child = Start-Process (Get-Process -Id $PID).Path -WorkingDirectory $work -PassThru -ArgumentList "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File $work\home.ps1 round elevated"
        WaitFor 'elevated' $child 12
        Shown 'elevated'
    }
    'admin' {
        Prepare
        $user = 'Bo Admin'
        $password = 'aA1!' + [Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(5))  # net user asks a question for more than 14 letters
        net user $user $password /add | Out-Null
        net localgroup Administrators $user /add | Out-Null
        Set-Content "$work\password.txt" $password
        foreach ($name in 'admin-elevated', 'admin-ordinary') {
            New-Item -ItemType Directory -Force "$work\out\home-$name" | Out-Null
            icacls "$work\out\home-$name" /grant "${user}:(OI)(CI)M" /Q | Out-Null
            Register-ScheduledTask $name -Force -User "$env:COMPUTERNAME\$user" -Password $password -RunLevel $(if ($name -eq 'admin-elevated') { 'Highest' } else { 'Limited' }) `
                -Action (New-ScheduledTaskAction -Execute (Get-Process -Id $PID).Path -WorkingDirectory $work -Argument "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File $work\home.ps1 round $name") `
                -Settings (New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -Priority 4 -ExecutionTimeLimit (New-TimeSpan -Hours 1)) | Out-Null
            Start-ScheduledTask $name
            WaitFor $name $null 10
            Shown $name
        }
    }
    'round' {
        $out = "$work\out\home-$Arg"
        try { Round $Arg *>&1 | Out-File "$out\round.txt" -Encoding utf8 } catch { "$_ $($_.ScriptStackTrace)" | Set-Content "$out\error.txt" }
        Set-Content "$out\done" done
        exit 0
    }
}
"---- what Defender found"
try { Get-MpThreatDetection | Format-List ThreatID, Resources, ProcessName, InitialDetectionTime } catch { "$_" }
exit $red
