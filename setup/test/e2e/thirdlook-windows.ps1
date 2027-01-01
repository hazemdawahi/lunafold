# Third look at D-1768 on a PC: npm puts lunafold.cmd, lunafold.ps1 and lunafold (for Git Bash) into its folder. The program is another Node that runs a file.
$W = Join-Path $env:RUNNER_TEMP "lf play"; $H = Join-Path $W "a home"; New-Item -ItemType Directory -Force "$H\.lunafold\bin" | Out-Null
Push-Location setup; npm ci --ignore-scripts 2>&1 | Out-Null; npm run build 2>&1 | Out-Null
New-Item -ItemType Directory -Force "$W\pack\assets" | Out-Null; Copy-Item -Recurse dist, package.json "$W\pack"; "x" | Set-Content "$W\pack\assets\x"
Pop-Location; Push-Location "$W\pack"; npm version --no-git-tag-version 0.4.0-rc.1 | Out-Null; npm pack 2>&1 | Out-Null; $env:NPM_CONFIG_PREFIX = "$W\global"; npm install -g .\lunafold-0.4.0-rc.1.tgz 2>&1 | Select-Object -Last 1; Pop-Location
Copy-Item (Get-Command node).Source "$H\.lunafold\bin\lunafold.exe"
Set-Location $W
'process.stdout.write(JSON.stringify(process.argv.slice(2)) + "\n"); process.exitCode = 7' | Set-Content say.cjs
'let n = 0; process.stdin.on("data", (d) => n += d.length).on("end", () => console.log(n))' | Set-Content reads.cjs
$env:USERPROFILE = $H; $env:HOME = $H; $env:NO_COLOR = "1"; $env:Path = "$W\global;$H\.lunafold\bin;$env:Path"
Get-ChildItem "$W\global" | ForEach-Object Name
"first: " + (Get-Command lunafold).Source
"--- PowerShell, as it is typed"
lunafold say.cjs run box -- cmd /c "a b"; "exit $LASTEXITCODE"
lunafold say.cjs -x --flag=1 -name:value 'single quote' 'dou"ble' '' ; "exit $LASTEXITCODE"
lunafold --version; lunafold nonsense-word; "exit $LASTEXITCODE"
"--- PowerShell, the program itself"
& "$H\.lunafold\bin\lunafold.exe" say.cjs run box -- cmd /c "a b"; "exit $LASTEXITCODE"
& "$H\.lunafold\bin\lunafold.exe" say.cjs -x --flag=1 -name:value 'single quote' 'dou"ble' ''; "exit $LASTEXITCODE"
"--- PowerShell, lunafold.cmd"
lunafold.cmd say.cjs run box -- cmd /c "a b"; "exit $LASTEXITCODE"
"--- PowerShell, npx lunafold"
npx lunafold say.cjs run box -- cmd /c "a b"; "exit $LASTEXITCODE"
npx lunafold --version
"--- cmd.exe"
cmd /c 'lunafold say.cjs run box -- cmd /c "a b" "c & d" "100%" & echo exit %errorlevel%'
cmd /c 'type say.cjs | lunafold reads.cjs'
"--- Windows PowerShell 5.1"
powershell.exe -NoProfile -ExecutionPolicy Bypass -Command 'lunafold say.cjs run box -- cmd /c "a b"; "exit $LASTEXITCODE"'
"--- Git Bash"
& "C:\Program Files\Git\bin\bash.exe" -c 'lunafold say.cjs run box -- sh -c "a \"b\" c"; echo exit $?'
"--- the program is no program"
"garbage" | Set-Content "$H\.lunafold\bin\lunafold.exe"; lunafold status; "exit $LASTEXITCODE"
Remove-Item "$H\.lunafold\bin\lunafold.exe"; lunafold status; "exit $LASTEXITCODE"
exit 0
