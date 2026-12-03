<#
.SYNOPSIS
    Exports the explicit NTFS rights of a Windows share, for Orrby to import.

.DESCRIPTION
    READ ONLY: this script changes nothing. It reads the access rules of the
    folders of a share (Get-Acl) and writes them to a JSON file, which you
    then import in Orrby.

    It walks the whole share, at every depth. It writes each folder down to
    -Depth levels below the share, and, deeper, each folder that does not
    inherit (AreAccessRulesProtected) or has explicit rules: Orrby needs
    every folder whose rights differ from its parent's, or that folder would
    inherit more in Orrby than Windows gives. For each folder it writes:
      - the path relative to the share;
      - AreAccessRulesProtected (true when the folder does not inherit the
        rights of its parent);
      - the explicit rules only (the inherited ones come from a parent that is
        already in the file): the SID, the account name, FileSystemRights,
        AccessControlType, InheritanceFlags and PropagationFlags.

    A folder the script cannot read, or a junction or symbolic link (its
    rights are not the share's), is noted in the file and on screen; the
    script goes on with the others. The file says Complete: true only when
    the whole share was read without such an error: Orrby previews any file
    but applies only a complete one. If folders cannot be read, run the
    script again with an account that can read every folder of the share.

    The file names the people and groups of the share and how folders are
    organised: keep it as you would keep a list of accounts.

.PARAMETER Path
    The share or folder to export, for example \\files01\Company or D:\Shares\Company.

.PARAMETER Depth
    How many levels of folders below the share to export in any case. 3 by
    default; 0 exports the share itself only. Deeper folders are still read,
    and written when they do not inherit or have explicit rules.

.PARAMETER OutFile
    The JSON file to write. orrby-rights.json in the current folder by default.

.EXAMPLE
    .\Export-OrrbyRights.ps1 -Path \\files01\Company

    Exports the share, three levels of folders, and every deeper folder
    whose rights differ from its parent's, to .\orrby-rights.json.

.EXAMPLE
    .\Export-OrrbyRights.ps1 -Path D:\Shares\Company -Depth 5 -OutFile C:\Temp\company-rights.json

.NOTES
    Needs Windows PowerShell 5.1 or PowerShell 7, run by an account that can
    read the permissions of the folders (an administrator of the file server).
    Format: orrby-ntfs-rights, version 1 (Complete since Orrby 0.7).
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true, Position = 0)]
    [ValidateNotNullOrEmpty()]
    [string] $Path,

    [ValidateRange(0, 64)]
    [int] $Depth = 3,

    [ValidateNotNullOrEmpty()]
    [string] $OutFile = 'orrby-rights.json'
)

Set-StrictMode -Version 3.0
$ErrorActionPreference = 'Stop'

Write-Host 'Export-OrrbyRights: read only, nothing on the share is changed.'

$root = Get-Item -LiteralPath $Path
if (-not $root.PSIsContainer) {
    throw "$Path is not a folder."
}
$rootFull = $root.FullName.TrimEnd('\')

$folders = [System.Collections.Generic.List[object]]::new()
$errors = [System.Collections.Generic.List[object]]::new()

# The relative path of a folder, with "\" separators; "" for the share itself.
function Get-RelativePath([string] $FullName) {
    $full = $FullName.TrimEnd('\')
    if ($full.Length -le $rootFull.Length) {
        return ''
    }
    return $full.Substring($rootFull.Length).TrimStart('\')
}

function Add-ExportError([string] $FullName, [string] $Message) {
    $relative = Get-RelativePath $FullName
    Write-Warning "Cannot read '$relative': $Message"
    $errors.Add([ordered]@{ Path = $relative; Message = $Message })
}

# FileSystemRights is an Int32 enum: GENERIC_READ is its sign bit. Write the
# mask as an unsigned number, as Windows stores it.
function ConvertTo-UInt32Mask($Rights) {
    return [BitConverter]::ToUInt32([BitConverter]::GetBytes([int] $Rights), 0)
}

# Export-Folder reads the rules of one folder, at the given level below the
# share, and writes it when it is within -Depth, does not inherit, or has
# explicit rules.
function Export-Folder($Item, [int] $Level) {
    $relative = Get-RelativePath $Item.FullName
    try {
        $acl = Get-Acl -LiteralPath $Item.FullName
    }
    catch {
        Add-ExportError $Item.FullName $_.Exception.Message
        return
    }

    $rules = [System.Collections.Generic.List[object]]::new()
    foreach ($rule in $acl.Access) {
        if ($rule.IsInherited -ne $false) {
            continue
        }
        $entry = [ordered]@{
            Sid               = $null
            Name              = [string] $rule.IdentityReference.Value
            FileSystemRights  = ConvertTo-UInt32Mask $rule.FileSystemRights
            AccessControlType = $rule.AccessControlType.ToString()
            InheritanceFlags  = $rule.InheritanceFlags.ToString()
            PropagationFlags  = $rule.PropagationFlags.ToString()
        }
        try {
            $entry.Sid = $rule.IdentityReference.Translate([System.Security.Principal.SecurityIdentifier]).Value
        }
        catch {
            # Orrby leaves this account out of the folder and says so.
            $entry.Error = $_.Exception.Message
        }
        $rules.Add($entry)
    }

    $protected = [bool] $acl.AreAccessRulesProtected
    if ($Level -gt $Depth -and -not $protected -and $rules.Count -eq 0) {
        return
    }
    $folders.Add([ordered]@{
            Path                    = $relative
            AreAccessRulesProtected = $protected
            Rules                   = $rules.ToArray()
        })
}

# The whole share, one folder at a time: a junction or a symbolic link
# points elsewhere (its rights are not the share's) and is never entered.
$queue = [System.Collections.Generic.Queue[object]]::new()
$queue.Enqueue(@($root, 0))
while ($queue.Count -gt 0) {
    $item, $level = $queue.Dequeue()
    Export-Folder $item $level
    $listErrors = $null
    $children = @(Get-ChildItem -LiteralPath $item.FullName -Directory -Force `
            -ErrorAction SilentlyContinue -ErrorVariable listErrors)
    foreach ($listError in $listErrors) {
        $target = [string] $listError.TargetObject
        if (-not $target) {
            $target = $item.FullName
        }
        Add-ExportError $target $listError.Exception.Message
    }
    foreach ($child in $children) {
        if ($child.Attributes -band [System.IO.FileAttributes]::ReparsePoint) {
            Add-ExportError $child.FullName 'skipped: a junction or a symbolic link'
            continue
        }
        $queue.Enqueue(@($child, ($level + 1)))
    }
}

$export = [ordered]@{
    Format  = 'orrby-ntfs-rights'
    Version = 1
    Root    = $rootFull
    Depth    = $Depth
    # Every folder was listed and read: Orrby applies only such a file.
    Complete = ($errors.Count -eq 0)
    Folders  = $folders.ToArray()
    Errors   = $errors.ToArray()
}

# UTF-8 without a byte order mark: Out-File would write UTF-16 (Windows
# PowerShell 5.1) or add a mark.
$json = ConvertTo-Json -InputObject $export -Depth 6
$outPath = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutFile)
[System.IO.File]::WriteAllText($outPath, $json, [System.Text.UTF8Encoding]::new($false))

$ruleCount = 0
foreach ($folder in $folders) {
    $ruleCount += $folder.Rules.Count
}
Write-Host ("Wrote {0}: {1} folders, {2} explicit rules, {3} folders not read." -f $outPath, $folders.Count, $ruleCount, $errors.Count)
if ($errors.Count -gt 0) {
    Write-Warning ('The file is not complete: Orrby will show it but not apply it. Run the script again ' +
        'with an account that can read every folder of the share.')
}
