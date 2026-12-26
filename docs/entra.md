# Connect Microsoft Entra ID

Last checked: 2026-12-15, against the code of 1.11.0 before its release: the names on the screens against `web/messages/en.json`, the messages and the limits against `internal/addons/entra` and the sign-in against `internal/directory` and `internal/api`, with their tests (a fake Microsoft Graph and a fake OpenID Connect provider, `go test -tags addontest`).

**Not tried on a real Entra tenant.** No Microsoft tenant was available for 1.11.0: everything below was tried against a fake Graph and a fake provider that Orrby's tests start, never against Microsoft. What this means:

- The permissions, the consent, the menus of the Entra admin center and the error codes (`AADSTS…`, 403, 404, 429) come from Microsoft's public documentation, not from a run. The thresholds of Graph's throttling and the delay of its "eventual" consistency are not known from a run either.
- The tokens of a real tenant were not seen: that the ID token carries `tid` and `oid`, what a guest's token holds, and what Entra ID does when a person has too many groups (the "overage") are as Microsoft documents them.
- The three national clouds (US Government, US Government DoD, China) were not tried, and the issuer of the China cloud, `https://login.partner.microsoftonline.cn`, was not checked at all.
- The times of a sync on the real Graph are an estimate (see [What it costs](#what-it-costs)).

If something behaves differently on your tenant, the messages of **Test** and the Journal are the places to look first.

## What the component does

With the **Entra ID** component (`entra`), the people and the groups of your Microsoft Entra ID tenant are copied into Orrby, the way [Directory (AD/LDAP)](directory.md) copies an Active Directory. It is for an organization that has no Active Directory of its own. You choose which groups of Entra ID get in. Orrby then:

- creates an account for each member of those groups, nested groups included;
- makes the members of one group you choose administrators of Orrby;
- creates an Orrby group for each group you sync, with its members;
- disables the account of someone who leaves those groups, or is disabled in Entra ID;
- syncs again every hour (from 15 to 1,440 minutes), or when you click **Sync now**.

Orrby reads Entra ID through Microsoft Graph with an application of your own, with a client secret, and **never writes** to it. It never checks a password: people sign in through [single sign-on (SSO)](sso.md), and Microsoft asks for the password. The component needs the SSO component, set for the same tenant; **Test** says what is missing. The accounts it makes show the source **Entra ID** in **Administration** > **Users**, and have no password in Orrby.

Only one directory at a time: Entra ID and **Directory (AD/LDAP)** cannot be added together (`409 addon_one_directory`: "One directory at a time: remove the AD/LDAP directory or Entra ID first."). With Entra Connect, the AD/LDAP directory already reads the accounts of your Active Directory: use that one. Removing one and adding the other in the same change is allowed. Like the other server components, Entra ID has no list of who can use it ([Who can use a component](addons.md#who-can-use-a-component)).

## Before you start

You need:

- **Single sign-on, added and set** for the same tenant: the issuer is `https://login.microsoftonline.com/<tenant id>/v2.0` (for the Global cloud), and **Requested scopes** includes `profile`. See [Entra ID, Keycloak or Authentik](sso.md#entra-id-keycloak-or-authentik). Leave its **access group** and **accepted domains** empty: with Entra ID, the sync is the door ([The door of the SSO](#the-door-of-the-sso)).
- **An administrator of your tenant** who can register an application and give it an administrator's consent.
- **Orrby's address** set, as for the SSO ([Before you start](sso.md#before-you-start)).
- **The groups** to sync, and, if you want administrators, a group for them (see below).

## Register the application in Entra ID

The menus of Entra ID change from time to time; these are the names Microsoft's documentation gives.

1. In the Microsoft Entra admin center, **App registrations** > **New registration**. Give it a name, such as `Orrby`, and keep the account type **Accounts in this organizational directory only**. Under **Redirect URI**, choose the platform **Web** and enter Orrby's return address exactly:

   ```
   <Orrby's address>/api/v1/auth/sso/callback
   ```

   It is the same address as the SSO's: one application can serve both the SSO and the sync. Copy the **Application (client) ID** and the **Directory (tenant) ID** it shows.
2. **API permissions** > **Add a permission** > **Microsoft Graph** > **Application permissions** (not Delegated), and add:
   - `GroupMember.Read.All`;
   - `User.Read.All`.

   Then **Grant admin consent for** your tenant. Without that click, Graph answers with a refusal and **Test** says "The permission GroupMember.Read.All is missing, or an administrator did not consent to it." Do not add `Directory.Read.All`: it reads far more than Orrby needs, and the component never asks for it.
3. **Certificates & secrets** > **New client secret**. Copy its **Value** at once: Entra ID shows it only once. Note its **expiry date**: you will enter it in Orrby.

## Add and set the component

In **Administration** > **Components**, add **Entra ID** (the SSO must be added, and the AD/LDAP directory not), then open its page with **Settings** on its card ([the page of a component](addons.md#a-components-page)). In its **Settings** section:

| Setting | What to enter |
| --- | --- |
| **Cloud** | **Global** unless your tenant is in a national cloud (see below). A closed list: an address is never typed. |
| **Tenant ID** | The Directory (tenant) ID, a GUID such as `00000000-0000-0000-0000-000000000000`. Not `common`, not `organizations`, not a domain name: only the id. |
| **Application (client) ID** | The Application (client) ID, a GUID. |
| **Client secret** | The secret's **Value**, from 1 to 1,024 characters. It goes to Orrby's vault of secrets, is never shown again and never returned by the API. **Erase the secret** removes it. |
| **Secret expiry date** | The date Entra ID shows next to the secret, as year-month-day. Optional, but it is what lets Orrby warn you. |
| **Groups to sync** | Search a group by name and choose it. At least one, 1,000 at most (Orrby keeps their identifiers, and reads their names from Entra ID). |
| **Orrby administrators group (optional)** | One group whose members become administrators. |
| **Include guests** | Off by default (see below). |
| **Sync every (minutes)** | From 15 to 1,440; 60 by default. |

If you change the cloud, the tenant or the application, the saved secret is erased when you save (it was given for the other one): enter it again.

### Test the connection

**Test** tries the settings on the page, with the secret you typed (or the saved one, if the cloud, the tenant and the application are the same), and saves nothing. It stops at the first of four steps that fails ("Step N of 4"):

1. **The token**: the tenant, the application and the secret are accepted by Entra ID (unknown tenant, unknown application, wrong or expired secret).
2. **The permissions**: Graph lets the application read the users (`User.Read.All`) and the groups (`GroupMember.Read.All`).
3. **The groups**: the administrators group, then each group to sync, exists, does not hide its members, and (for the administrators group) is closed. On success the test counts the people in each group.
4. **Single sign-on**: the SSO component is added and set for the issuer of this tenant, and asks for the `profile` scope.

A warning does not stop the test: a **synced** group that is a public Microsoft 365 group. "The group Finance is public: anyone in the tenant can join it and get an account." Anyone of your tenant can add themselves to a public group, and the next sync gives them an account. Choose a closed group, or make the group private in Entra ID. Each test is in the Journal. A test is limited to 6 a minute, and a search of groups to 30 a minute.

**Test** and the search of groups do not wait as long as a sync does. If Microsoft cannot be reached at all (a refused connection, no route, a name that does not resolve), they try a second time after one second, then answer "Microsoft Entra ID does not answer". If Microsoft answers "too many requests" (from Graph, or from the sign-in that gives the token) and asks to wait more than 5 seconds, they answer "Microsoft Graph is limiting requests" at once instead of waiting; a shorter wait is followed. If Graph answers with a server error (500, 502, 503, 504), they try a second time too, after the wait Graph asks for (one second when it asks for none) as long as it is 5 seconds or less; if it is still an error, or if the wait asked is longer, they answer "Microsoft Graph does not answer" at once. A test is stopped after two minutes. A sync keeps its six tries (1, 2, 4, 8 and 16 seconds apart) and follows what Graph asks for.

## The administrators group

The members of the group you name become administrators of Orrby at the next sync. So who can change that group decides who administers Orrby: **the group must be a security group that people cannot join by themselves**. Orrby checks it at each sync, and **Test** says it at step 3:

- a **Microsoft 365 group**, or a group whose visibility is **Public**, is refused: "The administrators group … must be a closed security group: a Microsoft 365 or public group can be joined by other people of the tenant." The sync then fails as a whole (`entra_admin_group_open`) and changes nothing;
- the best choice is a security group that Entra ID calls **assignable to roles**: only the privileged administrators of Entra ID can change its members;
- if the group is deleted in Entra ID, the sync fails as a whole too ("The administrators group no longer exists in Entra ID: nothing was changed."): no administrator loses the role because of a deleted group.

The first administrator, made at setup, stays a local account with its own password, the rescue administrator. A new member of the group gets the role at the next sync, through the same brake as the other changes ([What the sync does](directory.md#what-the-sync-does)).

## What the sync does

Click **Sync now** under **Synchronization**, or wait for the next one. **Sync now** answers at once ("Sync started."); the page asks Orrby for the progress every 2 seconds while it runs, and shows what was read and applied, or the problem. A sync reads Graph from start to finish, **and applies nothing if the read fails**: a refused request, an answer Orrby cannot read, more than 50,000 people, or more than 10 minutes. Nobody is disabled because Entra ID did not answer.

- **Who gets in.** The members of the groups to sync and of the administrators group, nested groups included. The name of the account is what comes before the `@` of the person's user principal name, in lower case (`alex@example.com` gives `alex`); an account disabled in Entra ID is disabled in Orrby. A person who is in no synced group gets no account, and the SSO refuses them.
- **Guests.** The guests of your tenant are left out unless you tick **Include guests**. A guest chooses their own email, hence the name Orrby makes for them: the account is named after the guest's `mail`, and the page **To link** shows the row as "Guest: <the address>". An administrator account is never linked to a guest ("An administrator account cannot be linked to a guest: a guest chooses their own email, hence this name.", `409 conflict_guest_admin`).
- **Groups.** Each synced group becomes an Orrby group of the same name. A group that no longer exists in Entra ID shows "not found in Entra ID" in the list of groups read, and its members are treated as having left it. A group that hides its members cannot be read: it is refused with "The group … hides its members: Orrby cannot read it."
- **Someone who leaves** the groups, or is disabled or deleted in Entra ID, is disabled at the next sync; the account is not deleted, and the same account is enabled again if the person comes back ([What the sync does](directory.md#what-the-sync-does)).
- **Names already taken**, reserved names, and names Orrby does not accept go to **To link**, as with the directory ([Names already taken](directory.md#names-already-taken-to-link)).

### The first sync is held

The first sync **changes nothing**: it is held as a preview. The page says "This is the first sync for this tenant. Nothing was changed: check the counts, then apply it." and counts the accounts that will be created, the names to link, the administrators, the groups and the guests left out. Click **Apply** and confirm to apply it ("Nobody is disabled."). Only an administrator can apply it. The first sync **after you change the tenant** is held in the same way, whatever the earlier ones did. Later syncs are applied at once, unless the brake of the directory holds them ([The brake](directory.md#what-the-sync-does)).

### Limits

- **1,000 groups** at most in the settings (the page and the API refuse more: "At most 1,000 groups.").
- **50,000 people** at most in the synced groups ("More than 50,000 people in the synced groups: nothing was changed.").
- **A sync that takes more than 10 minutes** is stopped and applies nothing.

## The client secret expires

A client secret of Entra ID has an end date. Orrby does not see it: you type it in **Secret expiry date**. Thirty days before it, an administrator sees a band: "The Entra ID client secret expires on 2027-03-01. Create a new one in Entra ID and enter it here before that date." (with the date of your secret), and the Journal gets a line. Create a new secret in Entra ID, enter its value and its date on the page of Entra ID, and save.

When the secret has expired, **the syncs stop and nothing is disabled**; the band says so ("syncs are stopped, nobody is disabled"). The accounts already linked keep signing in. If the SSO uses the same application, its own secret may need replacing too.

## How people sign in

People click the SSO button. The first time, Orrby links the person to the account the sync made for them, **by the object id (`oid`) of the token**, and signs them in; the next times, it checks the same thing again. It never reads the name or the email for this: see [SSO and Entra ID](sso.md#sso-and-entra-id) for the exact rule, which is the one exception to "never link by name or email". The person needs nothing else: no password, and no step in **My account**.

- **A person of your tenant without a synced account is refused**, even when the SSO's own access rule would let them in: the sync is the only door for the people of the tenant. No account is made by the SSO for them. The Journal says "no synced Entra ID account for this person". Add them to a synced group and sync. The same goes for a person of the tenant whose identity is linked to an account that the SSO made before Entra ID was added: the administrator links that account to the person's row in **To link**.
- **An Entra ID account cannot link or unlink its single sign-on** from **My account**: it links itself.
- **A disabled account, or one gone from Entra ID, is refused.**
- **A token that is not the account's** (another `oid`, another tenant, another issuer) is refused ("the token is not this Entra ID account's"), and nothing is linked.

### The door of the SSO

With Entra ID, **leave the SSO's access group and accepted domains empty**. The SSO shows its button when it has a door, and with Entra ID set up and ready, the sync is the door: only the people with a synced account get in. Orrby saves the SSO without either only while Entra ID is added, or added by the same **Save** on **Components**; the form of the SSO then says "Without an access group or domain, only Entra ID accounts sign in through single sign-on." Without Entra ID, the save is refused as before. The SSO alone never lets anyone in by these settings.
**If Entra ID is in error, or removed, the door of the SSO takes over for the people of the tenant**: with an empty access group and no domain, the button disappears and nobody signs in by SSO (removing Entra ID keeps these settings, and the next save of the SSO asks for a rule again); with an access group or domains, anyone they let in can sign in and get an account made by the SSO. An account that a sync made keeps its link and is still checked by its `oid`, but it signs in only if the SSO's own rule lets it in. An expired secret is not an error of this kind: it does not close the door ([The client secret expires](#the-client-secret-expires)).

### Changing the SSO application

The `sub` of a token belongs to the application: a new application in Entra ID gives the same person a new `sub`, with the same `oid`. When the SSO application changes, an Entra ID account whose only identity of this issuer came from the old application is moved to the new one at its next sign-in, when the token's `tid` and `oid` are the account's. Each move is in the Journal (`directory.sso_relinked_auto`). An account that holds more than one identity of this issuer is not moved: it is refused, and the Journal says so ("the Entra ID account is already linked to another identity"). Going back to the old application moves it again, with one more line.

## What goes to the journal

In **Administration** > **Journal** (the filter **Directory**), never with the secret, a token, a `sub` or an `oid`:

- each **Test**, with its result; the secret saved or erased (by hand, or because the cloud, the tenant or the application changed);
- the secret that expires soon, and the one that expired (one line a day);
- the accounts created, disabled and enabled again, the administrators granted, each held sync and each **Apply anyway**, as with the directory;
- each automatic link: "alex was linked to their Entra ID identity at their first sign-in" (`directory.sso_linked_auto`), and each move to a new application (`directory.sso_relinked_auto`). The details of these lines hold the names and the issuer, which contains the tenant's id (`https://login.microsoftonline.com/<tenant id>/v2.0`): it is not secret, and it is in every token. They never hold `sub`, `oid` nor a token;
- each refusal of a sign-in, with its reason.

## If something does not work

The messages of **Test** and of a failed sync:

| Message | What it means | What to do |
| --- | --- | --- |
| Unknown tenant: check the tenant ID. | Entra ID does not know this tenant. | Copy the Directory (tenant) ID again; it is a GUID, never a domain name. |
| Unknown application in this tenant: check the application ID. | The application is not in this tenant. | Copy the Application (client) ID again. |
| The client secret is refused. / The client secret has expired: create a new one in Entra ID. | The secret is wrong, or past its date. | Create a new secret, enter its **Value** (not its ID) and its date. |
| The permission GroupMember.Read.All is missing, or an administrator did not consent to it. (or User.Read.All) | The permission is not given as an application permission, or the consent was not granted. | **API permissions**: Application permissions, then **Grant admin consent**. |
| The group … does not exist in this tenant. | A chosen group was deleted, or its id is wrong. | Choose it again in the list. |
| The administrators group … must be a closed security group… | A Microsoft 365 or public group. | Use a security group, preferably assignable to roles. |
| Add and set single sign-on (SSO): people sign in through it. / … is set for another tenant: its issuer must be … / … must ask for the "profile" scope. | Step 4. | Set the SSO for the same tenant, with the `profile` scope. |
| Microsoft Graph is limiting requests; next try at …. | Graph answered "too many requests". | Nothing: Orrby waits and tries again. |
| Microsoft Graph sent an answer Orrby cannot read: nothing was changed. | An answer Orrby refuses (a page that is too big, too many pages, an address it will not follow). | Try again later; Orrby follows only the addresses of Graph itself. |
| The sync took more than 10 minutes: nothing was changed. | Too slow. | Choose fewer groups, or try again. |

## What it costs

- **At rest**: one background task, and no memory difference that could be measured (measured on 2026-12-16 without Docker, on servers started together: 15 minutes after the last action, 17.0 MB of anonymous memory with Entra ID unable to reach Microsoft, 15.8 MB with Entra ID synced, 16.5 MB without it); nothing when the component is not added. The binary and the image grow by a few hundred KB.
- **A sync** reads Graph in pages of at most 999 people, 4 requests at a time. For 10,000 people in 1,000 groups it makes 2,051 requests (measured, on the fake Graph). The first sync of 10,000 people took 7.4 s on a fake Graph on the same machine (measured; this is the time of Orrby itself, with no network in between); the memory peaked at 16.6 to 18 MiB during the read (measured). **The real Graph will be slower**: the read is estimated at 50 seconds to 2 minutes 30 for that size (estimated, not tried). Past this, the sync is stopped at 10 minutes.

## What Orrby does not do

- It does not write to Entra ID, and it does not read the password, the devices or the licences.
- It does not use delegated permissions or the Microsoft account of an administrator: only the application's own secret.
- It does not read the groups from the token. Entra ID leaves them out of a token with too many groups (the "overage"); Orrby reads them through Graph instead, which is why the SSO refuses such a token alone and points here.
- It does not sync a group that hides its members.
- It does not accept a cloud by address: only the four of the list. The national clouds are not tried.
- It does not work together with Directory (AD/LDAP).
