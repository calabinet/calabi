param(
    [Parameter(Mandatory = $true)][ValidateSet('Install', 'Apply', 'Remove')][string]$Action,
    [Parameter(Mandatory = $true)][string]$Program,
    [ValidateSet('on', 'off')][string]$State = 'off'
)
$ErrorActionPreference = 'Stop'
$name = 'Calabi.WinRemote.Inbound.v1'
$group = 'Calabi.WinRemote'
$mutex = $null
$locked = $false
try {
    # Serialize the elevated installer and SYSTEM daemon, especially uninstall
    # racing with a remote-control toggle. Only administrators and SYSTEM may enter.
    $security = New-Object Security.AccessControl.MutexSecurity
    $security.SetAccessRuleProtection($true, $false)
    foreach ($sid in @('S-1-5-18', 'S-1-5-32-544')) {
        $identity = New-Object Security.Principal.SecurityIdentifier($sid)
        $security.AddAccessRule([Security.AccessControl.MutexAccessRule]::new($identity, 'FullControl', 'Allow'))
    }
    $created = $false
    $mutex = [Threading.Mutex]::new($false, 'Global\Calabi.WinRemote.Firewall.v1', [ref]$created, $security)
    try { $locked = $mutex.WaitOne(2000) }
    catch [Threading.AbandonedMutexException] { $locked = $true }
    if (-not $locked) { throw 'Another Calabi remote firewall update is still running; retry.' }
    $Program = [IO.Path]::GetFullPath($Program)
    $policy = New-Object -ComObject HNetCfg.FwPolicy2
    $existing = @($policy.Rules | Where-Object { $_.Name -eq $name })
    foreach ($entry in $existing) {
        if ($entry.Grouping -ne $group -or $entry.ApplicationName -ne $Program) {
            throw 'The Calabi Windows remote firewall rule belongs to a different installation.'
        }
    }
    if ($Action -eq 'Remove') {
        foreach ($entry in $existing) { $entry.Enabled = $false }
        foreach ($entry in $existing) { $policy.Rules.Remove($name) }
        Write-Output 'Calabi Windows remote firewall rule removed.'
        exit 0
    }
    # Apply never grants a ZIP/dev binary permission without installer enrollment.
    if ($Action -eq 'Apply' -and $existing.Count -eq 0) { exit 0 }
    if ($Action -eq 'Apply' -and $State -eq 'off') {
        foreach ($entry in $existing) { $entry.Enabled = $false }
        Write-Output 'Calabi Windows remote firewall rule disabled.'
        exit 0
    }
    if (-not (Test-Path -LiteralPath $Program -PathType Leaf)) { throw 'Calabi executable not found.' }
    $rule = New-Object -ComObject HNetCfg.FWRule
    $rule.Name = $name
    $rule.Grouping = $group
    $rule.Description = 'Calabi native Windows remote control on its mesh adapter only; controlled in Calabi Mesh Settings.'
    $rule.ApplicationName = $Program
    $rule.Protocol = 6
    $rule.LocalPorts = '17404'
    $rule.LocalAddresses = '100.64.0.0/10'
    $rule.RemoteAddresses = '100.64.0.0/10'
    $rule.Direction = 1
    $rule.Action = 1
    $rule.Profiles = 2147483647
    $rule.EdgeTraversal = $false
    # Install only enrolls a disabled rule, even before Wintun exists. Only an
    # active listener after enabling Windows remote control enables it on calabi-mesh.
    $ready = $Action -eq 'Apply' -and $State -eq 'on'
    if ($ready) { $rule.Interfaces = @('calabi-mesh') }
    $rule.Enabled = $ready
    foreach ($entry in $existing) { $entry.Enabled = $false }
    foreach ($entry in $existing) { $policy.Rules.Remove($name) }
    $policy.Rules.Add($rule)
    if ($ready) { Write-Output 'Calabi Windows remote firewall rule applied to calabi-mesh.' }
    else { Write-Output 'Calabi Windows remote firewall rule enrolled, disabled until remote control is enabled.' }
} catch {
    [Console]::Error.WriteLine('Calabi Windows remote firewall: ' + $_.Exception.Message)
    exit 1
} finally {
    if ($locked) { $mutex.ReleaseMutex() }
    if ($null -ne $mutex) { $mutex.Dispose() }
}
