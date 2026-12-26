# Import the rights of a Windows share

Last checked: 2026-11-29, against `main` at 9ce2cfe: the names on the screens against `web/messages/en.json`, the messages against `internal/addons/ntfsimport`, and its tests (`go test -short -tags addontest ./internal/addons/ntfsimport/...`, passing; the one change since 2026-11-27 only names a warning on a Deny of a non-system SID). The values and the lab below were seen on 2026-11-27, in a lab: a Samba 4.22.11 domain controller (Active Directory) synced with the Directory (AD/LDAP) component, and a mounted space with the folders of a company share. Every value and message below is one seen during that check.

**The script `Export-OrrbyRights.ps1` has not run on a real Windows server yet** (no Windows machine was available for the check, and `pwsh` is not installed on the machine used on 2026-11-29). Only its tests and export files written by hand, in the exact format the script writes and Orrby reads, checked it. Orrby's side (preview, locks, apply, journal) was checked for real.

## What the component does

You already share folders from a Windows server, with NTFS permissions. With the **Import Windows rights** component, Orrby reads those permissions and gives the same access, folder by folder, in a team space or a mounted space:

1. a PowerShell script reads the permissions of the share on the Windows server, and writes them to a file. It changes nothing on the share;
2. you send that file to Orrby, and read a preview: who gets what, folder by folder, and what is not imported;
3. you apply it. Orrby replaces the own entries of each folder named in the file, in one go.

The rule above all others: **Orrby never gives more than Windows does.** When a Windows rule cannot be written in Orrby, Orrby gives less, or locks the folder for an administrator to set by hand.

How Windows permissions become Orrby levels:

| Windows permission | `FileSystemRights` in the file | Orrby level |
| --- | --- | --- |
| Full control | `2032127` | Full control |
| Modify | `1245631` (Modify, Synchronize) | Edit |
| Read & execute | `1179817` (ReadAndExecute, Synchronize) | Read |
| Read and Write, without Delete | | Read: Orrby's Edit level deletes and renames, which Windows does not grant here. The preview says so; raise it by hand if you want |
| Write, without Read | | Drop only |

Orrby only imports a rule that reaches the folder, its subfolders and its files (**This folder, subfolders and files** in Windows): an Orrby right always reaches everything below. A rule for **This folder only**, or for subfolders only, is shown and not imported.

The rules that give access to the machine itself are ignored: SYSTEM, CREATOR OWNER, BUILTIN\Administrators and the other system accounts. In Orrby, administrators already see everything. A Deny on BUILTIN\Administrators is not ignored: it locks the folder (see below).

## Before you start

- **Sync the directory first.** Windows names people and groups by their SID (`S-1-5-21-…`). Orrby finds them through the Directory (AD/LDAP) component, which reads the SID of each account and group at each sync: see [Connect Active Directory or LDAP](directory.md). A group that is not in **Groups to sync** is unknown to Orrby, and its rules are not imported. In the lab, the groups `Orrby`, `RH` and `Compta` were synced: 6 accounts (alex, chloe, emma, hugo, lucas, sarah) and 3 groups.
- **Have the space ready.** A team space (Administration > Team spaces), or a mounted space on the folders of the share (Administration > Storage). Not a personal space. The folders must have the same names as on the share; case is ignored. A folder of the file that the space does not have is listed and skipped. In the lab: a mounted space `Company`, with the folders `Archives`, `Commun`, `Compta`, `Compta/Factures`, `Comptes rendus`, `Comptes rendus/Été`, `Direction`, `RH` and `RH/Paie`.
- **Try it on a copy of the space first.** Create a second space with the same folders, import there, sign in as two or three people, and check what they see. Then import into the real space.
- **Sign in as an administrator, with your password.** An API token cannot preview or apply an import, even an administrator's.

The lab directory:

| Group | Members |
| --- | --- |
| `Orrby` | alex, emma, lucas, chloe, hugo, lea (disabled), and the group `Orrby-Prestataires` (sarah) |
| `RH` | emma, hugo |
| `Compta` | lucas |
| `OrrbyAdmins` | alex (administrator of Orrby) |

## Run the script on the Windows server

The script is in the Orrby repository: `deploy/windows/Export-OrrbyRights.ps1`. It needs Windows PowerShell 5.1 or PowerShell 7, and an account that can read the permissions of every folder of the share (an administrator of the file server). It is read only: it changes nothing on the share.

1. Copy `Export-OrrbyRights.ps1` to the file server, for example in `C:\Temp`.
2. Open PowerShell as that account, and run:

   ```powershell
   cd C:\Temp
   .\Export-OrrbyRights.ps1 -Path \\files01\Company
   ```

   or, with the local path of the share, 5 levels of folders, and another file:

   ```powershell
   .\Export-OrrbyRights.ps1 -Path D:\Shares\Company -Depth 5 -OutFile C:\Temp\company-rights.json
   ```

3. The script ends with a line such as `Wrote C:\Temp\orrby-rights.json: 10 folders, 16 explicit rules, 0 folders not read.` (the numbers of the lab share). If a folder could not be read, it says `The file is not complete: Orrby will show it but not apply it.` Run it again with an account that can read every folder.

| Parameter | What it does | Default |
| --- | --- | --- |
| `-Path` | The share or folder to export: `\\files01\Company` or `D:\Shares\Company` | (required) |
| `-Depth` | How many levels of folders to write in any case, from 0 to 64. Deeper folders are still read, and written when their rights differ from their parent's | `3` |
| `-OutFile` | The file to write (UTF-8) | `orrby-rights.json` in the current folder |

The script walks the whole share. It never enters a junction or a symbolic link (it notes them), and writes `"Complete": true` only when it read every folder without an error. It writes the explicit rules of each folder, not the inherited ones.

This was not tried, as no Windows machine ran the script: PowerShell may refuse to run a script copied from another computer, because of its execution policy.

The file names the people and groups of the share and how your folders are organised. Keep it as you keep a list of accounts, and delete it after the import. One folder of the lab file:

```json
{
    "Format": "orrby-ntfs-rights",
    "Version": 1,
    "Root": "\\\\files01\\Company",
    "Depth": 3,
    "Complete": true,
    "Folders": [
        {
            "Path": "RH",
            "AreAccessRulesProtected": true,
            "Rules": [
                {
                    "Sid": "S-1-5-21-914137130-3371158385-3267326024-1113",
                    "Name": "ORRBY\\RH",
                    "FileSystemRights": 1245631,
                    "AccessControlType": "Allow",
                    "InheritanceFlags": "ContainerInherit, ObjectInherit",
                    "PropagationFlags": "None"
                }
            ]
        }
    ],
    "Errors": []
}
```

`AreAccessRulesProtected: true` means the folder does not inherit from its parent: Orrby cuts its inheritance too.

## Read the preview

1. In **Administration** > **Components**, click **Add** on **Import Windows rights**, then **Save**.
2. On its page (**Settings** on its card): **File of the script**, choose the file; **Space**, choose the space; click **Preview**.

![The preview: six folders to set by hand, then each folder with what it gets](images/windows-rights-preview.png)

The preview shows, from the top:

- **Folders: 9 · entries: 3**: the folders found in the space, and the entries Orrby will write;
- **Folders to set by hand**: the folders that will be locked, and why (next section);
- **Replace also the rights of the space root**: see [Apply](#apply);
- one card per folder: **Inheritance cut** when Windows cuts it, then each entry (`RH · Write`), then each rule that is not imported and why. The root of the share is marked **Shown, not applied** while the box is unticked;
- **SIDs unknown to the directory**: the accounts and groups Orrby does not know, with the reason: `unknown to the directory`, `local account of a machine` (an account of the file server itself), `disabled account`, or `missing from the last sync`;
- **Folders not found in the space**, and **Folders the script could not read**, when there are some.

In the lab, the first file gave these entries, and each person could do exactly what Windows gave, no more:

| Folder | Windows | Orrby entry |
| --- | --- | --- |
| `RH` | `RH`: Modify | Group RH: Edit |
| `Compta` | `Compta`: Read & execute | Group Compta: Read |
| `Commun` | `Orrby`: Read & execute | Group Orrby: Read |
| `Direction` | `alex`: Full control | alex: Full control |

Signed in as each person: emma opened `Commun`, `RH` and `RH/Paie`, created a folder in `RH` and `RH/Paie`, and was refused one in `Commun` (403). lucas opened `Commun`, `Compta` and `Compta/Factures`, and was refused a folder in `Compta` (403). chloe and sarah opened `Commun` only. Nobody but alex and the administrators opened `Direction`.

## What is locked, and why

Windows has **Deny** rules. Orrby has none: a person gets the highest level of all their entries, theirs and their groups'. So a Deny cannot always be written in Orrby. When it cannot, Orrby **locks** the folder: inheritance cut, no entry, so only administrators open it. You then set it by hand, with **Permissions…** on the folder. Locking gives less than Windows, never more.

What the lab tried, with the second file, and what each person saw after applying it:

| Windows rule | What Orrby did | Seen after applying |
| --- | --- | --- |
| `Compta`: Deny Write for the group `RH` | Locked: “Deny” on a group | lucas no longer opens `Compta` |
| `RH/Paie`: Deny Read for emma, while the group `RH` gives Modify | Locked: “Deny” on a person that a group or a parent folder would let through | emma, and hugo too, no longer open `RH/Paie`. emma still edits `RH` |
| `Direction`: Full control and Deny Delete for alex | Capped: alex gets Read (`Write without delete in Windows: imported as read`) | not locked |
| `Commun`: Deny Write for `ORRBY\ancien-stagiaire`, a SID the directory does not know | Locked: “Deny” on an account or group Orrby does not know | chloe and sarah no longer open `Commun` |
| `Archives`: Deny Delete for `BUILTIN\Administrators` | Locked: same reason (a group of the machine that holds people) | nobody but the administrators |
| `Compta/Factures`: a rule the script could not translate (`"Error": "Some or all identity references could not be translated."`) | Locked: Unreadable rule in the export (it may have been a Deny) | nobody but the administrators |
| `Comptes rendus/Été`: Deny Write for `FILES01\stagiaire`, an account of the file server | Locked: “Deny” on an account or group Orrby does not know | nobody but the administrators |
| `Comptes rendus/Été`: Modify for `FILES01\scanner` | Not imported, listed as `local account of a machine` | |
| `Comptes rendus`: Modify for lea, whose account is disabled | Not imported, listed as `unknown to the directory`: the sync never creates a disabled account, so Orrby does not know it | |

A Deny at the root of the share cannot be carried into Orrby, as the root of a space cannot be locked: the import is then refused (`A “Deny” at the root of the share cannot be carried into Orrby: set that root by hand.`), and you set the root by hand. This case was not tried in the lab.

After applying, a locked folder shows no own entry and **Follow the parent folder's permissions** unticked. A folder imported normally shows its entries:

![The permissions of RH after the import: inheritance cut, group RH at Edit](images/windows-rights-folder.png)

## Apply

Click **Apply**, read the question, then click **Apply now**.

![Apply 3 entries to 9 folders? The own entries of these folders will be replaced.](images/windows-rights-confirm.png)

- Orrby replaces the own entries of each folder named in the file. A folder the file does not name keeps its rights.
- **Replace also the rights of the space root**, unticked by default: the root of the space keeps its rights. Ticked: the root gets the entries of the share root. If the share root gives no entry Orrby knows, the root of the space is left as it is, never emptied (`The root of the share gives no known entry: the root of the space keeps its rights.`).
- If the rights of the space changed since the preview, or you ticked or unticked the box after it, Orrby answers `The rights changed since the preview. Preview again.` (HTTP 409).

Orrby refuses to apply, even when the route is called directly:

| Case | Message |
| --- | --- |
| The script could not read some folders | `Cannot apply` · `The script could not read some folders: run it again with an account that can read the whole share.` |
| The file does not say `"Complete": true` | `The file does not cover the whole share (an older script or a cut file): run the script again with an account that can read the whole share.` (HTTP 422 `export_incomplete`) |
| Two paths name one folder: `Comptes rendus\Été` written twice, once with `é` as one character and once as `e` plus an accent | `These paths name the same folder: …` (HTTP 422 `blocked`) |
| An API token, even an administrator's | HTTP 403 `administrators only` |

![Cannot apply: the file is not complete](images/windows-rights-blocked.png)

A file with two folders whose names differ only by case (`Docs` and `docs`) is refused before the preview: `the folder "docs" appears twice`.

Each import writes in **Administration** > **Journal** one line for the space, then one line per folder: `admin imported the Windows rights into Company`, then `admin imported the Windows rights into RH`, and so on.

![The journal: one line for the space, then one per folder](images/windows-rights-journal.png)

## What the import does not do

- **It does not follow Windows afterwards.** It is a copy, made once. A change made later in Windows does not reach Orrby: run the script again and import again.
- **The cap is checked only when you apply.** If you later add a person to a group, that person can get more than Windows denied. After changing groups, import again or check the folders that were capped.
- It does not read the permissions of the share itself (the **Sharing** tab of Windows), only the NTFS permissions of the folders. It does not read the permissions of files.
- It does not create folders: a folder of the file that the space does not have is listed and skipped.
- It does not check the subfolders that the file does not name and that already have their own entries in Orrby.

## If something does not work

| What you see | Why | What to do |
| --- | --- | --- |
| People see the space, but at its root only the folders that lead to theirs, with the line "You only see the folders that are open to you" | The root of the space gives them nothing. In the lab, the share root gave the group `Orrby` Read & execute for **This folder only**: that rule is not imported. The space is still listed for everyone who has a folder open below the root: its root and the closed folders on the way show only the folders that lead to theirs, never a file, and nothing can be changed there. Someone with no folder open in the space does not see it | Nothing, if that is what Windows gives them. If they should see the whole root: when the share root gives a group Read on the whole share, tick **Replace also the rights of the space root** and apply again (in the lab, all four people then saw all of `Company`); otherwise give the group Read at the root of the space by hand, and cut the inheritance of the folders Windows keeps closed |
| A group is in **SIDs unknown to the directory** | The group is not synced | Add it to **Groups to sync** of the Directory (AD/LDAP) component, click **Sync now**, then preview again |
| A disabled account shows `unknown to the directory` | Orrby never creates a disabled account | Nothing to do: it gets nothing, as in Windows |
| `Cannot apply` | The script could not read every folder | Run the script again with an account that reads the whole share |
| `These paths name the same folder` | Two folders of the file differ only by how an accent is written | Rename one of them on the share, run the script again |
| `the folder "docs" appears twice` | Two folders of the file differ only by case | Rename one of them on the share, run the script again |
| `The rights changed since the preview. Preview again.` | Someone changed rights, or you changed the root box | Click **Preview**, then **Apply** |
| HTTP 403 `administrators only` | An API token, or an account that is not an administrator | Sign in to Orrby as an administrator, with your password |
