# How many plain saves Windows refuses an ordinary user, beside a look by the name and when nobody looks. NEVER joined.
param([int]$Plays = 40)
$ErrorActionPreference = 'Continue'
$work = 'C:\lunafold-look'
New-Item -ItemType Directory -Force "$work\out" | Out-Null
Set-Location app
go test -c -o "$work\sync.exe" ./internal/sync
if ($LASTEXITCODE) { 'DOES NOT COMPILE'; exit 1 }
robocopy internal\sync "$work\sync" /E /NFL /NDL /NJH /NJS | Out-Null
$user = 'Test Person'
$password = 'aA1!' + [Convert]::ToBase64String([Security.Cryptography.RandomNumberGenerator]::GetBytes(7)).Substring(0, 10)
net user $user $password /add | Out-Null
icacls $work /grant "${user}:(OI)(CI)M" /T /Q | Out-Null
@"
Set-Location $work\sync
`$env:LUNAFOLD_TEST_THROWAWAY = '1'
whoami | Set-Content $work\out\who.txt
& $work\sync.exe '-test.run=^TestWindowsALookRefusesNoSave`$/^(by_its_name|in_the_list_of_its_folder|nobody_looks_at_all)`$' '-test.v' '-test.count=$Plays' '-test.timeout=40m' *> $work\out\user.txt
Set-Content $work\out\exit.txt `$LASTEXITCODE
"@ | Set-Content "$work\inner.ps1"
$who = [pscredential]::new("$env:COMPUTERNAME\$user", (ConvertTo-SecureString $password -AsPlainText -Force))
$child = Start-Process (Get-Process -Id $PID).Path -Credential $who -LoadUserProfile -WorkingDirectory $work -PassThru -ArgumentList "-NoProfile -NonInteractive -ExecutionPolicy Bypass -File $work\inner.ps1"
$end = (Get-Date).AddMinutes(42)
while (-not $child.HasExited -and (Get-Date) -lt $end) { Start-Sleep 2 }
"who: $(Get-Content $work\out\who.txt), exit $(Get-Content $work\out\exit.txt)"
try { Get-MpComputerStatus | Format-List AMServiceEnabled, AntivirusEnabled, RealTimeProtectionEnabled } catch { "Defender: $_" }
$rows = Get-Content "$work\out\user.txt" | Select-String 'STATUS (.*?): (\d+) of (\d+) saves were refused'
$rows | ForEach-Object { [pscustomobject]@{ Way = $_.Matches[0].Groups[1].Value; Refused = [int]$_.Matches[0].Groups[2].Value; Saves = [int]$_.Matches[0].Groups[3].Value } } |
    Group-Object Way | ForEach-Object { "COUNT $($_.Name): $($_.Count) plays, $(($_.Group | Where-Object Refused -gt 0).Count) with a refusal, $(($_.Group | Measure-Object Refused -Sum).Sum) of $(($_.Group | Measure-Object Saves -Sum).Sum) saves refused" }
Get-Content "$work\out\user.txt" | Select-String 'STATUS' | Where-Object { $_ -notmatch ': 0 of' } | Select-Object -First 12 | ForEach-Object { $_.Line.Substring(0, [Math]::Min(600, $_.Line.Length)) }
exit 0
