# Connect Active Directory or LDAP

Last checked: 2026-11-29, against `main` (9ce2cfe, binary built with `make build`), in a lab: a Samba 4.22.11 domain controller (Active Directory, LDAPS with a private certificate authority) and an OpenLDAP 2.6.10 server (StartTLS), two Orrby servers (one per directory). Every value and message below is one seen during the checks of 2026-11-29. Not run: the refusal of **Link** while the account is being deleted (`409 user_deletion_running`; it is not in `main` yet), and the screenshots other than the one of **Gone from the directory** (they are those of 2026-11-27; the band of the page **Users** now reads "N names are already taken in Orrby.", without "of the directory").

## What the component does

If your people are in Microsoft Entra ID and you have no Active Directory, use the **Entra ID** component instead: [Connect Microsoft Entra ID](entra.md). **One directory at a time**: Directory (AD/LDAP) and Entra ID cannot be added together (`409 addon_one_directory`); remove one before you add the other. With Entra Connect, where your Active Directory feeds Entra ID, this page is the right one: Orrby reads your accounts from the Active Directory.

With the **Directory (AD/LDAP)** component, the people of your Active Directory, or of another LDAP server, sign in to Orrby with their usual password. You choose which groups of the directory get in. Orrby then:

- creates an account for each member of those groups, nested groups included;
- makes the members of one group you choose administrators of Orrby;
- creates an Orrby group for each group you sync, with its members;
- disables the account of someone who leaves those groups, or is disabled in the directory;
- syncs again every hour (from 15 to 1,440 minutes), or when you click **Sync now**.

The password stays in the directory: Orrby checks it with the directory at each sign-in. Users of the directory show the source **LDAP** in **Administration** > **Users**.

## Before you start

You need:

- **A service account that can read the directory.** Orrby reads with it and never writes. A plain user account is enough; give it a password that does not expire. In the lab: `CN=svc-orrby,OU=Service,DC=orrby,DC=test`.
- **An encrypted connection.** Either `ldaps://` (LDAP over TLS, port 636 by default), or `ldap://`, which Orrby always upgrades with StartTLS. Orrby never talks to a directory in clear, and there is no setting to allow it. With Active Directory, `ldaps://` is the usual choice; Samba answered on both.
- **The certificate of your certificate authority**, if your domain controllers have a certificate from your own authority (Active Directory Certificate Services, or a private CA): the text that starts with `-----BEGIN CERTIFICATE-----` (PEM format). A certificate from a public authority needs nothing.
- **The distinguished names (DN)** of the place where your people are, of the groups that get in, and of the group of administrators.

The lab had these groups:

| Group                | Members                                                        |
| -------------------- | -------------------------------------------------------------- |
| `Orrby`              | alex, emma, lucas, chloe, hugo, lea (disabled), and the group `Orrby-Prestataires` |
| `Orrby-Prestataires` | sarah                                                          |
| `RH`                 | emma, hugo                                                     |
| `Compta`             | lucas                                                          |
| `OrrbyAdmins`        | alex                                                           |

A ninth person, nathan, was in no group.

## Set it up and test it

1. In **Administration** > **Components**, click **Add** on **Directory (AD/LDAP)**, then **Save**. No restart is needed.
2. Fill in **Directory settings**, under the component. The values used in the lab:

| Field | Samba (Active Directory) | OpenLDAP |
| --- | --- | --- |
| Type of directory | Active Directory | Another LDAP server (OpenLDAP, 389, FreeIPA) |
| Server addresses | `ldaps://127.0.0.1:1636` | `ldap://127.0.0.1:2389` |
| Service account | `CN=svc-orrby,OU=Service,DC=orrby,DC=test` | `uid=svc-orrby,ou=Service,dc=orrby,dc=test` |
| Certificate authority (PEM) | the lab's Samba CA | the lab's OpenLDAP CA |
| Where to look for people (base DN) | `OU=People,DC=orrby,DC=test` | `ou=People,dc=orrby,dc=test` |
| People filter | empty: `(&(objectCategory=person)(objectClass=user))` | empty: `(objectClass=inetOrgPerson)` |
| Sign-in name attribute | `sAMAccountName` (default) | `uid` (default) |
| Unique identifier attribute | `objectGUID` (default) | `entryUUID` (default) |
| Disabled account attribute | not used: Orrby reads the account's state from Active Directory | `shadowExpire` |
| Groups to sync | `CN=Orrby,OU=Groups,DC=orrby,DC=test`<br>`CN=RH,OU=Groups,DC=orrby,DC=test`<br>`CN=Compta,OU=Groups,DC=orrby,DC=test` | the same, with `cn=` and `ou=` |
| Administrators group | `CN=OrrbyAdmins,OU=Groups,DC=orrby,DC=test` | `cn=OrrbyAdmins,ou=Groups,dc=orrby,dc=test` |
| Sync every (minutes) | `60` | `60` |

3. Type the service account's password, then click **Test**. Orrby connects, checks the certificate, signs in with the service account and counts the people under the base DN. In the lab: "The test worked. 8 people found." The count is everyone the filter finds under the base, not only the members of your groups: nathan is counted.
4. **Save**.

![The Directory (AD/LDAP) settings, in French: the end of the groups to sync, the administrators group, sync every 60 minutes, the result of Test ("The test worked. 8 people found."), then Sync now and the last syncs](images/directory-test.png)

The service account's password is kept in Orrby's vault of secrets, never in the settings: after a save the field shows "•••• saved", with **Replace**.

The card of the component shows what it costs at rest (in the lab: "about 3 MB of memory, 1 background task"), and, under **Synchronization**, the last syncs: their time, whether each was done or held, and the accounts created, updated, disabled and enabled again. In the lab, the sync applied with **Apply anyway** was not in that list: only the held one and the first one were.

## What the sync does

Click **Sync now** under **Synchronization**, or wait for the next hour.

**Who gets in.** The members of the groups to sync, and of the administrators group, nested groups included: in the lab, sarah got an account through `Orrby-Prestataires`, inside `Orrby`. nathan, in no group, got none, and his sign-in is refused. On OpenLDAP, the same sync gave the same six accounts (hugo included, as no local account had his name), and the same three groups. An account that is disabled in the directory is never created: lea got no account, and her sign-in is refused with "Wrong username or password." Active Directory says itself which accounts are disabled; on another LDAP server, name the attribute that marks them in **Disabled account attribute** (`shadowExpire` in the lab, where lea has `shadowExpire: 1`).

**Administrators.** The members of the administrators group are administrators of Orrby: alex was. The first administrator, made at setup, stays a local account, the rescue administrator, and still signs in with its own password.

A new member of the administrators group gets the role at the next sync, not when they first sign in: someone who signs in before Orrby has their account gets an ordinary one, and the next sync makes it an administrator. That sync goes through the brake below, so a too wide administrators group (all the domain's users, for example) never makes administrators one sign-in at a time.

**Groups.** Each group to sync becomes an Orrby group of the same name, with its members, kept up to date at each sync: `Orrby`, `RH` and `Compta` in the lab. Only the groups listed in **Groups to sync** become groups. To get `RH` and `Compta` in Orrby, list them there next to `Orrby`, as in the table above: with `Orrby` alone, their members got an account (they are in `Orrby` too), but `RH` and `Compta` did not appear.

**Someone who leaves.** When a person leaves the groups to sync, or is disabled or deleted in the directory, the next sync disables their Orrby account. The account is not deleted. In **Administration** > **Users**, the account shows **Disabled** and **Gone from the directory**, and the filter **Gone from the directory** lists only those. When the person comes back in a group, the next sync enables the same account again: emma, taken out of `Orrby` and `RH`, then put back, got her account back.

![Administration > Users, in French, with the band "3 names are already taken in Orrby." and the filter "Gone from the directory": chloe, emma and sarah, source LDAP, marked Disabled and Gone from the directory](images/directory-gone.png)

This picture comes from the lab on 2026-11-29: emma, chloe and sarah were taken out of their groups in the directory; the sync of the last two was held (2 accounts), then applied with **Apply anyway**.

**The brake.** A sync that would disable many accounts at once is held, and nothing changes until an administrator looks at it. It is held when, over the last 24 hours, the syncs would disable (or take out of a group) more than 10 % of the directory's accounts, and at least 2; when the directory returns no account at all, or an entry Orrby cannot read (no identifier, the same identifier twice, a name with a control character); or when more than one account would become an administrator. A name that Orrby only refuses as a username (it starts with a digit, has an accent, is shorter than 3 or longer than 32 characters, such as `2nd-line` or `josé.martin`) does not hold the sync: that person gets no account and goes to **To link**, and the rest of the sync applies, so people who left are still disabled. A held sync changes nothing: while it waits, the people who left keep their sessions and their API tokens (their password sign-in is refused at once, as the directory checks it). It covers a mistyped filter, a moved folder (OU) or a service account that lost its right to read, and the same done in small steps.

In the lab, after emma had been disabled once that day, taking her out of the groups again was held ("1 account" that day, 2 over 24 hours); disabling chloe and lucas on top of it gave "Sync held: 3 accounts would be disabled", with "Orrby stopped before changing anything, in case a filter was mistyped or a folder moved. Nothing was changed." **Apply anyway** applies it: the three accounts were then disabled. A script can read the held sync with `GET /api/v1/admin/directory/sync/held`.

A newer sync takes the place of a held one: the second held sync above replaced the first. If the change was a mistake, fix it in the directory and sync again: in the lab, emma, chloe and lucas were put back, and the next sync enabled their three accounts again.

## Names already taken ("To link")

Orrby never merges two accounts by itself. When a name from the directory is already the name of a local account or a local group, the sync leaves it out, and **Administration** > **Users** shows a band with the number of names taken and **Review**. The page **To link** lists them, each with three choices, applied with **Save**:

- **Link**: the local account becomes the directory's. Its password is erased, and it signs in with the directory from now on. Its files, rights and quota stay. Its open sessions, API tokens and remembered sign-in places end: whoever held the local account signs in again, as the directory's person. For an administrator, Orrby asks you to type the account's name first ("Type the account's name to link an administrator."). It refuses to link the last rescue administrator ("At least one local administrator with a password must stay: it signs in when the directory does not answer.", `409 rescue_admin`): make another local administrator with a password first.
  The list also holds accounts that single sign-on created (when the SSO component is set up): the row then adds "This account was created by single sign-on. Once linked, it loses its single sign-on link: the person links it again from My account > Single sign-on." (the wording of the screen; in the lab, alex's link then removed one identity, `count: 1` in the journal, and his next SSO sign-in was refused until he linked Dex himself). **Link** does the same for them, and also removes their SSO identities, because the person who signed in through the provider under that name may not be the person of the directory. The journal line gives the number of identities removed. The person links their own identity again from **My account** > **Single sign-on**, with their directory password; see [Single sign-on](sso.md). Their files, rights and quota stay.
- **Rename the local one**: the local account gets a new name and keeps everything else; the next sync creates the directory's account under the name. A name that is taken or does not follow the rule for usernames is refused ("Choose another name.").
- **Ignore**: the syncs leave that person out, and the local account stays as it is. The row moves to the list of ignored names at the bottom of the page, and no longer counts in the band of the page **Users**.

![The page "To link", in French: "The directory has hugo. Orrby already has a local account with this name.", with the buttons Link, Rename the local one and Ignore](images/directory-to-link.png)

In the lab, local accounts `hugo`, `emma`, `lucas` (all ordinary) and `alex` (an administrator) were made before the first sync. The sync created the two others and listed the four. **Link** on `hugo` and a sync: his account became a directory account (source LDAP, password erased in the database), kept its number, and joined the `RH` group. **Rename the local one** on `emma` with `hugo` or `Emma Old` was refused ("Choose another name."); with `emma.old` it worked, and the next sync created the directory's `emma`. **Ignore** on `lucas` left the local account alone, and the next syncs did not list it again. **Link** on `alex`, with the last rescue administrator being `alex` himself, was refused (`rescue_admin`); once the other administrator was enabled again, **Link** without his name was refused (`confirmName` invalid), and with `alex` it worked: his old session was ended.

**Reserved names.** Orrby never gives a directory account one of these names: `admin`, `administrator`, `root`, `orrby`, `system`, `support`, `security`, `postmaster`, `webmaster`. Such a name goes to **To link** even when no local account has it, and the page then offers only **Ignore**: no local account is made, and nobody can take the rescue administrator's name from the directory.

**Names Orrby does not accept.** A name that does not follow Orrby's rule for usernames (3 to 32 characters, lowercase letters without accents, digits, `.`, `_` and `-`, starting with a letter) goes to **To link** the same way, with only **Ignore**, and the row says the rule. Change the name in the directory: the next sync creates the account. An account Orrby already has, renamed in the directory to such a name, keeps its old name.

**A SID already taken.** When the directory gives a new person the SID of an account Orrby already has (one that left and was kept disabled), that person goes to **To link** next to that account, whether the sync or their first sign-in finds them, and their sign-in is refused with "Wrong username or password." The row says that the SID already is that of this account, which comes from the directory, and offers only **Ignore**: **Link** cannot work (the server answers `409 conflict_stale`, the account already is a directory account), nor can **Rename the local one** (the SID stays with that account). The row also says what frees the SID: delete the disabled account that holds it, if it is not coming back (its row goes with it, and the next sync or the person's next sign-in makes their account with that SID). Before 1.1.0 the row offered the three choices. The same way, a row whose name a directory account or group holds offers **Rename the local one** and **Ignore**, not **Link**. Checked on 2026-12-03 by the tests `TestDirectoryConflictsSayWhatLinkCannotDo` and `TestDeletingTheHolderFreesTheSID` (`internal/api`) and `web/src/lib/directory/sid-taken.test.ts`, not in the lab. In the lab, emma left the groups (her account was disabled), then a new person, tom, got emma's SID: the sync listed `tom` next to emma, and tom's sign-in was refused. When the account that holds the SID is still in the directory, it gives the SID up in the same sync, and the new person's account is made at their first sign-in; the row may stay in the list until the next sync.

In the second run, `CN=Domain Admins,CN=Users,DC=orrby,DC=test` was added to **Groups to sync** and the base DN widened to `DC=orrby,DC=test`. The domain's `Administrator` then went to **To link** as `administrator`, with no local account and only **Ignore**, and no account was made for it.

**The kind of the row.** A row of **To link** comes from the directory that made it: LDAP, or Entra ID. **Link** works only for a row of the directory that is added now. After you replace this directory by Entra ID (or the other way round), the rows of the removed one stay in the list, and **Link** on them is refused (`409 conflict_directory_removed`: "This row comes from a directory that is no longer added: link it after adding that directory again, or ignore it."); **Rename the local one** and **Ignore** still work. The accounts of the removed directory stay too, as they were. Linking a local account to a row of Entra ID removes all its SSO identities ([SSO and Entra ID](sso.md#sso-and-entra-id)); the rows of Entra ID name their guests ("Guest: …"), see [Connect Microsoft Entra ID](entra.md#what-the-sync-does).

The band in **Administration** > **Users** counts all the names to link, from the directory and from the single sign-on component ([SSO and the directory together](sso.md#sso-and-the-directory-together)).

## Follow the domain's password rule

Directory accounts change their password in the directory, with the domain's rule. Local accounts (the rescue administrator, accounts made by hand) follow Orrby's rule ([Password rules](teams.md#password-rules)). To give them the domain's rule, tick **Follow the directory’s rule** in **Administration** > **Security**. Orrby reads the domain's minimum length and its complexity rule; complexity becomes "at least 3 kinds out of 4" (upper case, lower case, digit, special character).

In the lab (`minPwdLength` 10, complexity on), the rule became 10 characters and 3 kinds out of 4. Creating a local account then refused `Abcdefgh1` (too short), `abcdefghijk` and `abcdefgh12` (not enough kinds), and accepted `Abcdefgh12`. The rule is shown read-only with the date it was read, and is read again at each sync.

## What goes to the journal

Each step of the directory is in **Administration** > **Journal** (the filter **Directory**), never with a password or a certificate: each **Test** with its result and the server's address, the service account's password set (not its value), each setting changed (its name only), the accounts created, disabled and enabled again, the administrators granted, each held sync and each **Apply anyway**, and the password rule changes. The lines of the three choices of **To link** and of the syncs, as the Journal writes them: "admin2 linked alex to “alex” from the directory" (for an account that single sign-on created: "…, and unlinked its single sign-on identities (1)"), "admin2 ignored “lucas” from the directory", "admin2 ran the directory sync: 2 accounts created, 0 updated, 0 disabled; 3 groups created, 0 updated", "The directory sync was held: it affected 2 accounts", "admin2 applied the held sync: 2 accounts disabled", "Single sign-on refused for zoe: name to link (taken or reserved)". **Rename the local one** is a change of the account's name ("old_name" and "new_name" in its details). In the lab, none of the passwords used appeared in the journal or in Orrby's log.

## If something does not work

The messages below are the ones **Test** gave in the lab.

| Message | What it means | What to do |
| --- | --- | --- |
| The server's certificate is not trusted. Paste the certificate of its CA. | The server's certificate comes from an authority Orrby does not know. With `ldaps://`, Orrby shows who issued it and for which names (in the lab: `CN=Orrby Lab samba CA`, for `dc1.orrby.test`, `localhost` and `127.0.0.1`); with StartTLS (OpenLDAP), the message came without these details. | Paste the certificate of that authority in **Certificate authority (PEM)**. |
| The service account's DN or password is wrong. | The service account could not sign in. | Check the DN and type the password again. |
| The directory does not answer. Check the address and the port. | Nothing answers at that address (in the lab: a wrong port), or the address starts with `ldaps://` on a port that expects StartTLS (`ldaps://127.0.0.1:2389` on the OpenLDAP). | Check the address, the port, and that the firewall lets Orrby reach the server. On port 389, use `ldap://`. |
| Wrong username or password. (at sign-in) | The password is wrong, or the person is disabled in the directory, or in none of the groups to sync. | Check the person's groups and state in the directory, then **Sync now**. |

## What it costs

Measured in the lab, on Linux amd64: the memory Orrby holds (RSS) at rest, 60 seconds after a start, with nobody signed in. Without the component: 52.5 MB (2026-11-29; 51.8 MB on 2026-11-27). With the directory and the SSO component set up and synced against the Samba: 54.2 MB (2026-11-29; on 2026-11-27, the directory alone gave 54.1 MB with OpenLDAP and 55.2 MB with Samba). The figure moves from one start to the next, and right after sign-ins it went up to 87 MB for a few minutes, then down. A sync of the lab (8 people, 5 groups) took 51 ms with Samba, and 36 ms, then 27 ms, with OpenLDAP (measured on 2026-11-27, not run again).

## What Orrby does not do

- It never writes to the directory: no password change, no new account, no group change. Passwords are changed in the directory.
- It does not read Microsoft Entra ID (Azure AD) on its own: Entra ID without an Active Directory on site has no LDAP. Use the single sign-on component (OpenID Connect) and make the groups by hand in Orrby.
- It does not merge an account of the directory with a local account of the same name: you choose, in **To link**.
- It does not cut anyone between two syncs. A person disabled in the directory, or taken out of the groups, can no longer sign in with their password, but keeps their open sessions and their API tokens until the next sync disables their Orrby account (every 60 minutes, or **Sync now**). To cut them at once, disable their account in **Administration** > **Users**.
- Removing the component disables no one. The directory's accounts can no longer sign in with a password, but their open sessions and their API tokens keep working, and no sync disables those who leave any more. Before removing it, disable in **Administration** > **Users** the accounts that must lose their access.
