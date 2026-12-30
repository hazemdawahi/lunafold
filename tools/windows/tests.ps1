# The Windows tests on one of GitHub's machines (.github/workflows/windows.yml, contracts/DECISIONS.md D-430).
#   build [race]    builds one test program for each package into C:\lunafold-tests, with a copy of the sources beside it
#   admin           makes a second account for the tests that need a stranger, and runs them as this user
#   user            makes an ordinary user and runs the same programs as that user
#   round <name>    what the two call: runs every program and writes its output below out\<name>
#   day-build       builds Lunafold as a release has it and what one day of a PC needs (e2e/windows), and copies the rest beside it
#   day             that day as this user, who is signed in: Windows starts the background program from its task
#   day-user        the same day as an ordinary user, who is not: the program starts itself (D-869)
#   jobs, jobs-user the day of a PC that takes commands (e2e/windows/jobs.test.ts), as the same two; each day needs a new machine
#   day-round <name>    what the four call
# It adds users and switches Developer Mode and the virus scan, and the day changes the registry and the home folder of its
# user: only for a machine that is thrown away afterwards.
param([Parameter(Mandatory)][ValidateSet('build', 'admin', 'user', 'round', 'day-build', 'day', 'day-user', 'jobs', 'jobs-user', 'day-round')][string]$What, [string]$Arg = '')
$ErrorActionPreference = 'Stop'
if ($What -notin 'round', 'day-round' -and -not $env:GITHUB_ACTIONS) { throw 'this changes the machine: it runs on GitHub only' }

$work = 'C:\lunafold-tests'
$packages = 'sync', 'proc', 'ownfile', 'envfile', 'keephere', 'agents/claude', 'agents/codex', 'agents/basic', 'runtime/power', 'runtime/daemon', 'runtime/control', 'runtime/config', 'runtime/secrets', 'runtime/values',
    'agentstate', 'runtime/engine', 'runtime/cli', 'runtime/wrapper', 'runtime/node', 'runtime/tray', 'runtime/winstart', 'firstlook'
# A command on a PC and its big files (D-1140 to D-1145).
$ofJobs = 'jobs', 'jobs/keeper', 'jobs/store', 'jobs/tools', 'runtime/jobhost', 'runtime/starts', 'runtime/keepawake', 'runtime/hardware', 'data', 'data/disk', 'data/inuse', 'runtime/datasync', 'runtime/datapipe'
# windows.yml gives each part a machine of its own. The tests of sync take longer than all of 'rest' together, so they have five,
# which run what has such a name: sync-1 the longest ones, sync-5 the longest with git, sync-2 the storm, those about Windows and some
# with git, and sync-3 and sync-4 all that is left. A new test is in one of them by itself. cmd takes neither | nor ^ in an argument. A
# part that needs more than 15 of its 20 minutes ($testMinutes) is too full: a slow machine does not end it, and that looks like a test
# that hangs.
$part = $env:LUNAFOLD_TEST_PART
$run, $skip = @{ 'sync-1' = 'Test[SW]', 'Test[SW][it][no][dr]'; 'sync-2' = 'Test[GSW][it][not][AC-Gdr]', ''
    'sync-3' = 'Test[0-9A-K_]', 'TestGit[A-Gdr]'; 'sync-4' = 'Test[L-RT-VX-Z]', ''; 'sync-5' = 'TestGitB', '' }["$part"]
$packages = @(switch ($part) {
    { $_ -in 'sync-1', 'sync-2', 'sync-3', 'sync-4', 'sync-5' } { 'sync' }
    'jobs' { $ofJobs }
    'rest' { $packages | Where-Object { $_ -ne 'sync' } }
    default { if ($part) { throw "no part of the tests is called $part" }; $packages + $ofJobs }
})
# The other tests of firstlook are about Unix paths.
$which = @{ 'firstlook' = '-test.run=TestWindows' }
if ($run) { $which['sync'] = "-test.run=$run" }
if ($skip) { $which['sync'] += " -test.skip=$skip" }
$testMinutes = 20   # one test program
$roundMinutes = 22  # all of them, side by side
# What the other round skips has to pass in this one.
$must = @{
    admin = 'sync TestWindowsDiskIsPulledDuringARescan', 'sync TestWindowsLinksInDeveloperMode', 'sync TestWindowsGitChecksOutDuringScans',
        'runtime/control TestAnotherAccountIsKeptOut', 'runtime/control TestAnotherAccountIsRefusedByItsProcess',
        'runtime/control TestHookOfAnElevatedProgram', 'runtime/winstart TestWindowsStart',
        'jobs/keeper TestWindowsAJobOutlivesItsTask', 'jobs/keeper TestWindowsStopOfPythonAndNode', 'runtime/daemon TestWindowsADaemonOfTheTask',
        'runtime/daemon TestWindowsStaysAwakeForACommand', 'runtime/keepawake TestWindowsNamesTheRequest', 'data/disk TestWindowsAWorkspaceOnAnotherVolume'
    user = 'sync TestWindowsTakesALinkOfAnotherDevice', 'sync TestWindowsGitChecksOutDuringScans'
}
# In both.
$always = 'sync TestWindowsWatchHearsWhatARuleBringsBack', 'sync TestWindowsDiskSendsACleanRepository', 'runtime/cli TestTheDaemonOutlivesItsTerminal',
    'runtime/daemon TestSupervisorThatWasEndedStartsAgain', 'runtime/wrapper TestWrapperInAConsole', 'runtime/wrapper TestPanicPutsTheConsoleBack',
    'runtime/wrapper TestTerminateEndsAStubbornClaude', 'runtime/engine TestAWrapperWhosePidAnotherProgramGotIsGone',
    # A command that outlives its agent, and its stop.
    'jobs/keeper TestWindowsAJobOutlivesItsDaemon', 'jobs/keeper TestWindowsStop', 'proc TestWindowsCtrlCReachesTheCommand',
    'jobs/keeper TestWindowsASleepOfThePC', 'jobs/keeper TestWindowsTheKeeperGoesFirst', 'jobs TestWindowsAStopOnAFullDisk',
    'jobs TestWindowsHoldWaitsForAFileThatIsHeld', 'jobs/store TestWindowsListFollowsAJob',
    # Its start on this PC: the words, the environment, who may, and an update beside it.
    'jobs/tools TestWindowsQuoteThroughCmd', 'jobs/tools TestWindowsQuoteForTheCommandsOfCmd', 'runtime/cli TestRunningOfAComputer',
    'runtime/starts TestWindowsAStartBecomesAJob', 'runtime/starts TestTheEndOnAPC', 'runtime/starts TestWindowsANoteThatAScannerHolds',
    'runtime/daemon TestWindowsTheVariablesOfANewTerminal', 'runtime/daemon TestWindowsAPythonThatTheFirstHalfMakes',
    'runtime/daemon TestWindowsTheEnvironmentIsInNoFile', 'runtime/daemon TestWindowsAnAdministratorTakesNoCommands',
    'runtime/daemon TestWindowsAnUpdateBesideACommand', 'runtime/keepawake TestWindowsAsksAgainAfterAWake', 'runtime/hardware TestWindowsAToolThatHangs',
    # No save of a program fails, and what it has open is left alone.
    'data/disk TestWindowsAFileThatAProgramHas', 'data/disk TestWindowsKeepsAFileThatAProgramHas', 'data/disk TestWindowsAFolderThatAProgramIsIn',
    'data/disk TestAProgramThatSavesAllTheTime', 'data/inuse TestWindowsLook', 'sync TestWindowsSpaceDirWaitsForAProgram',
    'runtime/datasync TestWindowsSavesWhereGitIgnores', 'runtime/datasync TestNothingOpensWhatGitIgnoresWithoutAJob',
    'runtime/datasync TestAStartTakesWhatBothComputersHave', 'runtime/datasync TestWindowsACommandMovesAFolder',
    'sync TestWindowsSavesBesideTheFileSync', 'sync TestWindowsDiskLeavesTheFilesOfACommandAlone'

function Build {
    New-Item -ItemType Directory -Force "$work\bin", "$work\out" | Out-Null
    foreach ($d in 'app', 'contracts') {
        robocopy $d "$work\$d" /E /NFL /NDL /NJH /NJS | Out-Null
        if ($LASTEXITCODE -ge 8) { throw "robocopy: $LASTEXITCODE" }
    }
    Copy-Item $PSCommandPath "$work\tests.ps1"
    Set-Location app
    $flags = @(if ($Arg -eq 'race') { '-race' })
    $failed = @()
    go build -o "$work\bin\test2json.exe" cmd/test2json
    if ($LASTEXITCODE) { throw 'test2json does not build' }
    go build -o "$work\bin\fake-acp-agent.exe" ./cmd/fake-acp-agent
    if ($LASTEXITCODE) { $failed += 'cmd/fake-acp-agent' }
    foreach ($p in $packages) {
        go test @flags -c -o "$work\bin\$($p -replace '/', '-').exe" "./internal/$p"
        if ($LASTEXITCODE) { $failed += $p }
    }
    if ($failed) { Write-Output "::error::does not build: $($failed -join ', ')"; exit 1 }
}

# Round runs the programs side by side, each in the folder of its package, as go test does.
function Round([string]$name) {
    $out = "$work\out\$name"
    New-Item -ItemType Directory -Force $out | Out-Null
    $groups = whoami /groups /fo csv /nh | ConvertFrom-Csv -Header Name, Type, SID, Attributes
    $admin = $groups.SID -contains 'S-1-5-32-544'
    "User: $([Security.Principal.WindowsIdentity]::GetCurrent().Name), an administrator: $admin, $(($groups | Where-Object SID -Like 'S-1-16-*').Name), TEMP: $env:TEMP" |
        Set-Content "$out\about.txt"
    whoami /groups /priv | Add-Content "$out\about.txt"
    if ($admin -ne ($name -eq 'admin')) { throw "the round $name runs as the wrong user" }
    $env:LUNAFOLD_TEST_THROWAWAY = '1'
    $env:GODEBUG = 'schedtrace=2147483647'  # app/internal/proc/awake.go: Go 1.27.5 can stand still for a minute without it
    if ($name -eq 'user') { $env:LUNAFOLD_TEST_NO_LINKS = '1' }  # AsUser took the right to make links away
    $env:LUNAFOLD_TEST_FAKE_AGENT = "$work\bin\fake-acp-agent.exe"
    $env:LUNAFOLD_TEST_OTHER_USER, $env:LUNAFOLD_TEST_OTHER_PASSWORD = Get-Content "$work\other.txt"
    $packages | ForEach-Object -ThrottleLimit 4 -Parallel {
        $file = $_ -replace '/', '-'
        $exe = "$using:work\bin\$file.exe"
        Set-Location "$using:work\app\internal\$_"
        $tests = ($using:which)[$_]
        cmd /c "$exe -test.v=test2json $tests -test.timeout=$($using:testMinutes)m > $using:out\$file.txt 2>&1"
        Set-Content "$using:out\$file.exit" $LASTEXITCODE
    }
    Set-Content "$out\done" done
}

# Report turns the output of a round into the lines of go test -json, and prints what failed, what was skipped and what was
# measured, and when Windows set its clock meanwhile, which a test that compares times can fail on. A package without one
# passed test has failed.
function Report([string]$name) {
    $out = "$work\out\$name"
    $bad = @(); $skipped = @(); $measured = @(); $good = [Collections.Generic.HashSet[string]]::new(); $passed = 0
    foreach ($p in $packages) {
        $file = $p -replace '/', '-'
        if (-not (Test-Path "$out\$file.txt")) { $bad += "$p did not run"; continue }
        $first = $passed
        cmd /c "$work\bin\test2json.exe -p $p < $out\$file.txt > $out\$file.json"
        $lines = [hashtable]::new([StringComparer]::Ordinal); $open = [hashtable]::new([StringComparer]::Ordinal); $before = $bad.Count
        foreach ($line in [IO.File]::ReadLines("$out\$file.json")) {
            $e = $line | ConvertFrom-Json
            if (-not $e.Test) { continue }
            switch ($e.Action) {
                'run' { $open[$e.Test] = $true; $lines[$e.Test] = [Collections.Generic.List[string]]::new() }
                'output' {
                    if ($lines.Contains($e.Test)) { $lines[$e.Test].Add($e.Output.TrimEnd()) }
                    if ($e.Output -match 'STATUS (.+)') { $measured += "$p $($Matches[1].TrimEnd())" }
                }
                'pass' { $open.Remove($e.Test); $passed++; [void]$good.Add("$p $($e.Test)") }
                'skip' { $open.Remove($e.Test); $skipped += "$p $($e.Test): $(($lines[$e.Test] | Where-Object { $_ -notmatch '^\s*(===|---)' }) -join ' ')" }
                'fail' {
                    $open.Remove($e.Test); $bad += "$p $($e.Test)"
                    Write-Output "::group::FAIL $p $($e.Test)"; $lines[$e.Test] | Select-Object -Last 60; Write-Output '::endgroup::'
                }
            }
        }
        foreach ($t in $open.Keys) { $bad += "$p $t did not end" }
        $exit = if (Test-Path "$out\$file.exit") { (Get-Content "$out\$file.exit").Trim() } else { 'none' }
        if ($exit -ne '0' -and ($open.Count -or $bad.Count -eq $before)) {
            if ($bad.Count -eq $before) { $bad += "$p ended with $exit" }
            Write-Output "::group::The end of $p"; Get-Content "$out\$file.txt" -Tail 80; Write-Output '::endgroup::'
        }
        if ($passed -eq $first) { $bad += "$p has no test that passed" }
        # Its last line: a program can also end with 0 between two tests.
        if ($exit -eq '0' -and -not (Select-String "$out\$file.txt" -Pattern '^\x16?PASS\s*$' -Quiet)) { $bad += "$p ended before its last test" }
    }
    $must[$name] + $always | Where-Object {
        $p, $test = $_.Split(' ')
        $here = $p -ne 'sync' -or -not $run -or ($test -cmatch $run -and -not ($skip -and $test -cmatch $skip))
        $p -in $packages -and $here -and -not $good.Contains($_)
    } | ForEach-Object { $bad += "$_ has to pass here" }
    $text = @("$name`: $passed passed, $($bad.Count) failed, $($skipped.Count) skipped") + ($bad | ForEach-Object { "FAIL $_" }) +
        ($skipped | ForEach-Object { "SKIP $_" }) + ($measured | ForEach-Object { "MEASURED $_" }) +
        @(Get-WinEvent -ErrorAction SilentlyContinue -FilterHashtable @{
                LogName = 'System'; ProviderName = 'Microsoft-Windows-Kernel-General'; Id = 1; StartTime = (Get-Item $out).CreationTime
            } | ForEach-Object { "CLOCK $($_.Message -replace '\s+', ' ')" })
    Set-Content "$out\summary.txt" $text
    Get-Content "$out\about.txt" -TotalCount 1 -ErrorAction SilentlyContinue
    $text
    Add-Content $env:GITHUB_STEP_SUMMARY (@('```') + $text + '```')
    if ($bad) { exit 1 }
}

# NewUser makes an account of the group Users that may read the tests, and gives back its password.
function NewUser([string]$user) {
    $password = 'aA1!' + [Convert]::ToBase64String([Security.Cryptography.RandomNumberGenerator]::GetBytes(7)).Substring(0, 10)
    net user $user $password /add | Out-Null
    if ($LASTEXITCODE) { throw "cannot make the user $user" }
    icacls $work /grant "${user}:(OI)(CI)RX" /Q | Out-Null
    $password
}

# DayBuild puts the program under test, built as release.yml builds it, and the test's own ones into day\bin, and copies what
# the day runs into day\src: the folder of the job is not open to every user.
function DayBuild {
    New-Item -ItemType Directory -Force "$work\day\bin", "$work\out" | Out-Null
    Copy-Item $PSCommandPath "$work\tests.ps1"
    $version = (Get-Content setup\package.json | ConvertFrom-Json).version
    $ld = "-s -w -X main.version=$version"
    $env:CGO_ENABLED = '0'
    Push-Location app
    foreach ($b in @('lunafold', $ld), @('lunafoldw', "$ld -H=windowsgui")) {
        go build -trimpath -tags lunafold_tray -ldflags $b[1] -o "$work\day\bin\$($b[0]).exe" ./cmd/lunafold
        if ($LASTEXITCODE) { throw "$($b[0]) does not build" }
    }
    foreach ($p in 'fake-acp-agent', 'lf-unix-proxy') {
        go build -o "$work\day\bin\$p.exe" "./cmd/$p"
        if ($LASTEXITCODE) { throw "$p does not build" }
    }
    Pop-Location
    foreach ($d in 'contracts', 'e2e', 'machine', 'providers', 'router', 'setup') {
        robocopy $d "$work\day\src\$d" /E /NFL /NDL /NJH /NJS | Out-Null
        if ($LASTEXITCODE -ge 8) { throw "robocopy: $LASTEXITCODE" }
    }
}

# DayRound is the day itself, and the one that takes commands when its name begins with jobs. The exit status of the tests is in
# the file exit.
function DayRound([string]$name) {
    $out = "$work\out\day-$name"
    New-Item -ItemType Directory -Force $out | Out-Null
    $env:LUNAFOLD_TEST_THROWAWAY = '1'
    $env:LUNAFOLD_E2E_BIN_DIR = "$work\day\bin"
    $env:LUNAFOLD_E2E_STATE_DIR = "$out\runs"
    $env:LUNAFOLD_E2E_REQUIRE_SCENARIOS = '1'
    $env:LUNAFOLD_PC_HUB_COPY = "$out\hub-copy.json"
    $env:LUNAFOLD_PC_ROUND = $name
    $env:CI = 'true'
    Set-Location "$work\day\src\e2e"
    # The scenes of the jobs stand more on their own, and one push has to show all that is red.
    $file = if ($name -like 'jobs-*') { 'windows/jobs.test.ts --bail 0' } else { 'windows/day.test.ts' }
    whoami /groups | Select-String 'S-1-16-' | Set-Content "$out\about.txt"
    cmd /c "node node_modules\vitest\vitest.mjs run --config windows\vitest.config.ts $file > $out\day.txt 2>&1"
    Set-Content "$out\exit" $LASTEXITCODE
}

function DayReport([string]$name) {
    $out = "$work\out\day-$name"
    foreach ($file in 'about.txt', 'day.txt') { if (Test-Path "$out\$file") { Get-Content "$out\$file" -Tail 400 } }
    $exit = if (Test-Path "$out\exit") { (Get-Content "$out\exit").Trim() } else { 'none' }
    if ($exit -ne '0') { Write-Output "::error::the day of a PC ($name) ended with $exit"; exit 1 }
}

# AsUser starts the round as a new user of the group Users, on a PC where such a user may make no links: Developer Mode, which
# these machines have, is off. A scheduled task would need the right to sign in as a batch job, which that group does not have.
# Its name, and with it its home folder, has a space, as many real ones have.
function AsUser([string]$round = 'round', [string]$name = 'user', [string]$user = 'Test Person') {
    reg add HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock /v AllowDevelopmentWithoutDevLicense /t REG_DWORD /d 0 /f | Out-Null
    if ($LASTEXITCODE) { throw 'cannot switch Developer Mode off' }
    $password = NewUser $user
    New-Item -ItemType Directory -Force "$work\out\$name" | Out-Null
    icacls "$work\out\$name" /grant "${user}:(OI)(CI)M" /Q | Out-Null
    $who = [pscredential]::new("$env:COMPUTERNAME\$user", (ConvertTo-SecureString $password -AsPlainText -Force))
    try {
        $child = Start-Process (Get-Process -Id $PID).Path -Credential $who -LoadUserProfile -WorkingDirectory $work -PassThru `
            -ArgumentList "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File $work\tests.ps1 $round $($name -replace '^day-')"
    } catch {
        Write-Output "::error::nothing ran as an ordinary user: $_"; exit 1
    }
    $end = (Get-Date).AddMinutes($roundMinutes)
    while (-not $child.HasExited -and (Get-Date) -lt $end) { Start-Sleep 2 }
    if (-not $child.HasExited) { taskkill /T /F /PID $child.Id | Out-Null; Write-Output '::error::the round of the ordinary user did not end' }
    if (Test-Path "$work\out\$name\error.txt") { Get-Content "$work\out\$name\error.txt" }
}

# AsPerson starts a day in a task of this user without the rights of an administrator, as the terminal of a person who is signed
# in has them. The steps of a job have all of these rights, and a daemon with them takes no commands (D-1143). A task gets its
# variables from the registry alone, so where the programs of this job are goes along in a file.
function AsPerson([string]$name) {
    $out = "$work\out\day-$name"
    New-Item -ItemType Directory -Force $out | Out-Null
    Set-Content "$work\path.txt" $env:PATH
    $me = [Security.Principal.WindowsIdentity]::GetCurrent().Name
    # Without a priority of its own a task runs slower than other programs.
    Register-ScheduledTask 'the-day-of-a-pc' -Force `
        -Action (New-ScheduledTaskAction -Execute (Get-Process -Id $PID).Path -WorkingDirectory $work -Argument "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File $work\tests.ps1 day-round $name") `
        -Principal (New-ScheduledTaskPrincipal -UserId $me -LogonType Interactive -RunLevel Limited) `
        -Settings (New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -Priority 4 -ExecutionTimeLimit (New-TimeSpan -Hours 1)) | Out-Null
    Start-ScheduledTask 'the-day-of-a-pc'
    $end = (Get-Date).AddMinutes($roundMinutes)
    while (-not (Test-Path "$out\exit") -and -not (Test-Path "$out\error.txt") -and (Get-Date) -lt $end) { Start-Sleep 2 }
    if (-not (Test-Path "$out\about.txt")) { Write-Output "::error::Windows did not start the task: $((Get-ScheduledTaskInfo 'the-day-of-a-pc').LastTaskResult)" }
    elseif (-not (Test-Path "$out\exit")) { Write-Output '::error::the day did not end' }
    if (Test-Path "$out\error.txt") { Get-Content "$out\error.txt" }
    Stop-ScheduledTask 'the-day-of-a-pc' -ErrorAction SilentlyContinue
    Unregister-ScheduledTask 'the-day-of-a-pc' -Confirm:$false
}

# OwnFolders gives this process the folders of the user it runs as: it was started with the variables of the administrator,
# and GetFolderPath answers from these.
function OwnFolders {
    Get-ChildItem env: | Where-Object Name -Match '^(GITHUB|RUNNER|ACTIONS)_' | ForEach-Object { Remove-Item "env:$($_.Name)" }
    $sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $env:USERPROFILE = (Get-ItemProperty "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\$sid").ProfileImagePath
    $env:APPDATA = "$env:USERPROFILE\AppData\Roaming"
    $env:LOCALAPPDATA = "$env:USERPROFILE\AppData\Local"
    $env:USERNAME = [Environment]::UserName
    $env:HOMEDRIVE = Split-Path -Qualifier $env:USERPROFILE
    $env:HOMEPATH = Split-Path -NoQualifier $env:USERPROFILE
    $env:TEMP = $env:TMP = "$env:LOCALAPPDATA\Temp"
    New-Item -ItemType Directory -Force $env:TEMP | Out-Null
    if (Test-Path "$work\path.txt") { $env:PATH = Get-Content "$work\path.txt" }
}

switch ($What) {
    'build' { Build }
    'admin' { 'Other Person', (NewUser 'Other Person') | Set-Content "$work\other.txt"; Round 'admin'; Report 'admin' }
    'user' { AsUser; Report 'user' }
    'day-build' { DayBuild }
    'day' { DayRound 'signed-in'; DayReport 'signed-in' }
    'day-user' { AsUser 'day-round' 'day-user' "Zo$([char]0xEB) Person"; DayReport 'user' }  # and a letter outside ASCII
    'jobs' { AsPerson 'jobs-signed-in'; DayReport 'jobs-signed-in' }
    'jobs-user' { AsUser 'day-round' 'day-jobs-user' "Zo$([char]0xEB) Person"; DayReport 'jobs-user' }
    'day-round' { try { OwnFolders; DayRound $Arg } catch { "$_ $($_.ScriptStackTrace)" | Set-Content "$work\out\day-$Arg\error.txt"; exit 1 } }
    'round' { try { OwnFolders; Round $Arg } catch { "$_ $($_.ScriptStackTrace)" | Set-Content "$work\out\$Arg\error.txt"; exit 1 } }
}
exit 0  # not the exit code of the last program above
