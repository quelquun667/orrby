# Sign in with single sign-on (SSO)

Last checked: 2026-11-29, against `main` (9ce2cfe, binary built with `make build`), in a lab: Dex 2.46.1 (`ghcr.io/dexidp/dex:v2.46.1`) as the OpenID Connect provider, with its users and groups read from a Samba 4.22.11 Active Directory, and the directory component set up on the same Samba; a second Dex (one local user, no Active Directory) for the reserved name. Every value and message below is one seen during the checks of 2026-11-29 or of 2026-11-27. Run again on 2026-11-29: **Set it up**, **Why it is closed by default**, the refusals of **What the lab showed** (all but the first two rows), **Link your account to SSO**, **Linked accounts without a password**, **SSO and the directory together** (both cases, and the reserved name from a second Dex), **If something does not work** (a stopped provider), and the figures of **What it costs**. Not run again, and still as of 2026-11-27: the two first rows of **What the lab showed**, and the screenshots. Only Dex was tried: Entra ID, Keycloak and Authentik were not.

Last checked: 2026-12-11 for "Before you start" and "If you change Orrby's address": against the pull request #106 (02706e83); the setup in the lab was not run again, and no real provider was tried after a change of address.

## What the component does

With the **Single sign-on (SSO)** component, people sign in to Orrby through your identity provider (Entra ID, Keycloak, Authentik, Dex…) with OpenID Connect. The sign-in page shows a second button, **Sign in with** followed by the provider's name. The person goes to the provider's page, signs in there, and comes back to Orrby signed in.

![The sign-in page, in French: the usual form, then "or" and the button "Se connecter avec Dex" (Sign in with Dex)](images/sso-sign-in.png)

The first time a person signs in, Orrby creates their account, with their personal space. Their name comes from the provider (`preferred_username`). These accounts show the source **SSO** in **Administration** > **Users**. They have no password in Orrby.

The SSO never makes an administrator, and never brings groups: you put SSO accounts in groups by hand in Orrby. The administrators come from Orrby, or from the directory component ([Connect Active Directory or LDAP](directory.md)).

## Before you start

You need:

- **Orrby's address**, set in **Administration** > **Security** (**Orrby's address**) or with `ORRBY_BASE_URL` (the variable wins), for example `https://files.example.com`. Orrby builds the return address from it. Use `https://`: the provider sends the person back to that address. The lab used `http://127.0.0.1:18470`, which a browser accepts only because it is the machine itself.
- **A client for Orrby at the provider** (also called an application or a relying party): a confidential client with a secret, for the "authorization code" flow. Declare this return address (redirect URI) there, exactly:

  ```
  <Orrby's address>/api/v1/auth/sso/callback
  ```

  In the lab: `http://127.0.0.1:18470/api/v1/auth/sso/callback`.
- **The provider's issuer**: the address the provider gives for OpenID Connect, starting with `https://`. Orrby reads the rest from `<issuer>/.well-known/openid-configuration`. In the lab: `https://127.0.0.1:5556/dex`.
- **The certificate of your certificate authority**, only if the provider has a certificate from your own authority (a provider inside your network). A provider with a public certificate needs nothing.
- **A way to choose who gets in**: a group that the provider puts in the `groups` claim, or the domains of your people's email addresses.

### If you change Orrby's address

The return address is built from Orrby's address, so a new address means a new return address: change it at the provider too, exactly (`<new address>/api/v1/auth/sso/callback`), or the provider refuses the sign-in. The window that saves the address says so when the component is added. A sign-in started before the change ends with the address it started with, which the provider compares to the one it was given. Not tried with a real provider: only the tests, with a stand-in provider.

## Set it up

1. In **Administration** > **Components**, click **Add** on **Single sign-on (SSO)**, then **Save**. No restart is needed.
2. Fill in **Single sign-on settings**, under the component. The values used in the lab:

| Field | Lab value |
| --- | --- |
| Provider address (issuer) | `https://127.0.0.1:5556/dex` |
| Client ID | `orrby` |
| Client secret | the secret of the client at Dex |
| Certificate authority (PEM) | the lab's Dex CA |
| Access group | `Orrby` |
| Accepted domains | empty |
| Provider name | `Dex` |
| Groups claim | `groups` (default) |
| Name claim | `preferred_username` (default) |
| Requested scopes | `openid`, `email`, `profile`, `groups` |

3. Press **Save**. The client secret is kept only by a save, and a secret made of spaces only is refused. **Test** also takes a secret you have just typed, without saving it nor keeping it anywhere, so you can try it before saving; with nothing typed, it uses the saved one (before 1.1.0 it answered "No client secret is saved." until a save; checked on 2026-12-03 by the tests `TestSSOTestTakesTheTypedSecret` of `internal/addons/sso` and `directory-settings.dom.test.ts`, not in the lab).
4. Click **Test**. Orrby reads the provider's configuration, checks its certificate and its signing keys. In the lab: "The test worked."

![The single sign-on settings, in French: the issuer, the client ID, the client secret saved, the access group Orrby, the accepted domains left empty, the provider name Dex and the groups claim](images/sso-settings.png)

**The client secret** is kept in Orrby's vault of secrets, never in the settings, and Orrby never shows it again: after a save the field shows "•••• saved", with **Replace**. If you change the issuer, Orrby erases the saved secret, and you type it again: in the lab, `GET /api/v1/addons/sso/status` said `"secretSet":false` right after the change.

**The provider name** is the text of the button: `Dex` gave "Sign in with Dex" in English and "Se connecter avec Dex" in French. Empty, the button reads "Sign in with SSO".

### Why it is closed by default

Without a limit, anyone your provider knows could create an account in Orrby: a guest of your Entra ID tenant, or every account of a public provider. So the SSO lets nobody in until you set an **access group**, or at least one **accepted domain**:

- **Access group**: only the people whose `groups` claim holds this exact value get in. With Dex reading Active Directory, the claim holds the short names of the groups, nested groups included.
- **Accepted domains**: only the people whose email is verified by the provider and ends with one of these domains get in.

Saving the settings without either is refused with "Enter an access group or at least one accepted domain: without either, nobody can sign in.", unless the Entra ID component is added, or added by the same **Save**: its sync is then the door ([SSO and Entra ID](#sso-and-entra-id)). **Test** says "No access group nor accepted domain: nobody can sign in."

## What the lab showed

The lab's people are the same as in [Connect Active Directory or LDAP](directory.md): the group `Orrby` holds alex, emma, lucas, chloe, hugo, lea (disabled) and the group `Orrby-Prestataires`, which holds sarah. nathan is in no group. Each one clicked **Se connecter avec Dex** (the first two rows are from the check of 2026-11-27, when only the SSO component was set up; with the directory component on the same Samba, sarah already had an account, so her sign-in went to **To link** until she linked it, see below) and typed their directory password on Dex's page.

| Person | Settings | What happened |
| --- | --- | --- |
| alex | access group `Orrby` | Signed in. Account created, source SSO, with a personal space. |
| sarah | access group `Orrby` | Signed in, through the nested group `Orrby-Prestataires`. |
| nathan, in no group | access group `Orrby` | Refused by Orrby: "Single sign-on did not work. If it keeps happening, tell your administrator." Dex leaves the `groups` claim out for someone in no group, so the Journal says "the groups claim is missing from the token" (reason `groups_missing`), not "not in the access group". |
| lucas, in `Orrby` and `Compta` | access group `RH` | Refused by Orrby, same message. The Journal says "not in the access group" (reason `access_group`). |
| lea (disabled) | access group `Orrby` | Refused by Dex, on its own page: "Invalid Username and password." She never reached Orrby. |
| nathan | accepted domain `orrby.test`, no access group | Signed in. Account created, source SSO, no password. |
| sarah | accepted domain `autre.test`, no access group | Refused by Orrby, same message (reason `domain`, "domain not accepted"). |

Each of these refusals is in **Administration** > **Journal**, with its reason ("not in the access group", "domain not accepted" or "the groups claim is missing from the token"), and in Orrby's log with a short code:

```
{"level":"WARN","msg":"sso sign-in refused","reason":"access_group"}
{"level":"WARN","msg":"sso sign-in refused","reason":"domain"}
```

The person sees the same message for every refusal, on purpose: the reason is for the administrator. No token, code or secret appeared in the journal or in the log. `GET /api/v1/addons/sso/status` also gives the last refusal, with its code and time.

## Link your account to SSO

A person who already has an account in Orrby (a directory account, or a local one) links it to the provider once, from **My account**. After that, the button **Sign in with** the provider's name opens the same account, with the same files and rights, and the password keeps working (unless an administrator turned on [Linked accounts without a password](#linked-accounts-without-a-password)).

1. Sign in the usual way, with the directory or the local password.
2. Open **My account** and find the card **Single sign-on**. It says "Not linked yet" and shows **Link my account**. The card only exists when the component is set up.
3. Click **Link my account**. Orrby asks for your password (the directory's, for a directory account), and a verification code if the account has the two-step verification. A session opened with an API token cannot do this.
4. Click **Continue to** the provider's name. The provider asks you to sign in, then brings you back to **My account**: "Your account is linked. You can now sign in with the single sign-on button." The card now says "Linked to Dex since …" and "Identité liée : alex" in the French screenshot below ("Linked identity: alex" in English): the name the provider gave, so you can see which of its accounts is linked.
5. Sign out, then use the SSO button: you arrive in the same account.

![The card Single sign-on in My account, in French, with the window "Lier votre compte à Dex" asking for the password](images/sso-link-dialog.png)

![The card Single sign-on once linked, in French: "Lié à Dex depuis le 27 novembre 2026 à 02:49" and "Identité liée : alex", with the button Délier](images/sso-link-identity.png)

A link always asks you to sign in again at the provider, even if you are already signed in there: Orrby adds `prompt=login` and `max_age=0` to the address it sends (a normal sign-in does not). When the token comes back, Orrby also checks its `auth_time` claim: a sign-in older than the start of the link, less 60 seconds for clock differences, is refused ("The link did not go through: the provider did not ask you to sign in again. Start again and sign in when it asks; if it goes on, tell your administrator."), and a token without `auth_time` is accepted, with the line "the token has no auth_time" in Orrby's log, because some providers ignore `max_age`. **Dex always sends `auth_time`**, equal to its `iat`, the moment of the sign-in, with or without `prompt=login` (seen in the lab with `check-dex.sh`), so with Dex the check always has something to read. Dex asked for the password again in the lab, but it also does so for every sign-in, since it keeps no session of its own with Active Directory: this lab does not prove that a provider with a session honours `prompt=login`.

The link must end in the same browser, without signing out in between, and within 5 minutes. Orrby refuses it when the provider's person is already linked to another account, when the account is already linked to this provider (unlink first), or when the access group or the accepted domains refuse the person. The return from the provider never signs anyone in: it only adds the link.

To undo it, click **Unlink** and type the password (and the verification code, if the account has the two-step verification). An account created by the SSO cannot be unlinked, because the SSO is its only way in.

## Linked accounts without a password

An administrator can decide that the accounts linked to single sign-on sign in through the provider only: **Administration** > **Components** > **Single sign-on (SSO)**, the switch **Accounts linked to single sign-on no longer sign in with a password**. It is off by default.

When it is on:

- **Who it concerns.** An account linked to the provider from **My account** (a local account or a directory account). For a directory account, it is the directory's password that Orrby no longer takes. An account the SSO created has no password anyway: nothing changes for it. An account that is not linked keeps its password.
- **The rescue administrator keeps the password.** A local administrator, enabled, with a password, always signs in with it, linked or not: it is the way in when the provider does not answer or is wrongly set.
- **The sign-in page.** A wrong password gets the usual "Wrong username or password", the same as for any account: it tells nobody whether the account exists or is linked. Only the right password of a linked account gets "This account signs in through single sign-on" ("Ce compte se connecte par la connexion unique" in French), and the SSO button takes the main colour. No session is opened and the verification code is not asked. This refusal is not counted as a wrong password. The journal keeps it as a refused sign-in with the reason `sso_required` ("single sign-on required"), and Orrby's log has the line "sign-in refused: the account signs in through single sign-on".
- **My account.** A linked account reads "This account signs in with *provider* only: the administrator turned off the password sign-in of linked accounts, so it cannot be unlinked", and **Unlink** is not offered; Orrby refuses it too (`403 sso_required`), since unlinking would give the password back. An account not linked yet reads, before it links, that once linked it no longer signs in with a password. The rescue administrator can still unlink.
- **Sensitive actions.** An account that no longer signs in with its password cannot type it to [confirm it is you](accounts.md#confirm-it-is-you): it confirms at the provider, which asks it to sign in again (`prompt=login`, `max_age=0`). The same goes for an account the SSO created, and the same page says what the person sees. The rescue administrator confirms with its password.
- **Sessions already open stay valid** until they end (24 hours, or 30 days with "Stay signed in"). Turning the option on signs nobody out.

The option holds only while single sign-on works. When the component is removed, in error, or cannot sign anyone in (no provider, no client secret, or neither an access group nor an accepted domain), the passwords work again, so that nobody is locked out. It is the same while the connection is closed: with no client secret, or with neither an access group nor an accepted domain, ticking the switch changes nothing, and the passwords still work. An account linked only to a former provider (the issuer was changed since) is not concerned either: only the identity of the provider set now counts, so its password works until the former provider is set again.

## SSO and the directory together

Orrby links an SSO sign-in to an account only by the provider's own identifier for the person (the issuer and `sub`), never by name or email. So when the same person exists both ways, Orrby never merges by itself and never makes a second account. The name goes to **Administration** > **Users** > **Review** (the page **To link**), and who links depends on which account came first. In the lab, with the directory component and the SSO both set up on the same Samba:

- **The directory account came first** (chloe, made by the directory sync). The person links it herself, as above. In the lab, chloe signed in with her Windows password, linked Dex from **My account** (password asked again, then Dex's page), signed out, clicked **Se connecter avec Dex**, and arrived in the same account (same personal space). The administrator does nothing. Until she has linked, her SSO sign-in is refused, and **To link** lists chloe, from the SSO provider, with only **Ignore**: "The person links this account themself, from My account > Single sign-on."
- **The SSO account came first** (alex signed in by SSO before the directory was added). The first sync did not create a second alex: it listed him in **To link**, from the directory. The administrator clicks **Link**. In the lab, alex stayed the same account (same personal space and files), became a directory account, and signed in with his Windows password. He became an administrator at the next sync, because `OrrbyAdmins` says so.
  **Link removes the account's SSO identities.** The person who signed in through the provider under that name may not be the person of the directory, so the administrator's click must not keep giving the provider a way into the account. In the lab (2026-11-27 with alex, again on 2026-11-29 with zoe, an account the SSO had created: `count`: 1, her open session ended, her `GET /spaces` after the SSO attempt answered 401), after **Link**, alex clicked **Se connecter avec Dex** again and typed his password on Dex's page: Orrby refused it (back on the sign-in page, "Single sign-on did not work"), the journal holds `directory.sso_refused` with the reason `to_link`, and `GET /spaces` answered 401. Alex then signed in with his Windows password and linked Dex himself from **My account** (see above): that proves he is the person of the directory. After that the SSO button opened the same account, the same personal space. The journal line of **Link** (`directory.conflict_linked`) says how many identities were removed (`count`: 1), and **Administration** > **Journal** shows "… linked alex to “alex” from the directory, and unlinked its single sign-on identities (1)". The account's files, rights and quota stay.

![The page "To link", in French: the SSO provider has "chloe"; Orrby already has an account with this name; the person links it herself from My account > Single sign-on; only Ignore](images/sso-to-link-self.png)

![The page "To link", in French: "admin" from the SSO provider, a reserved name, with only Ignore; then alex, emma and sarah from the directory, with Link, Rename the local one and Ignore](images/sso-to-link.png)

The second picture is from an earlier run of the lab, before alex was linked.

**Reserved names.** Orrby never gives an SSO account one of these names: `admin`, `administrator`, `root`, `orrby`, `system`, `support`, `security`, `postmaster`, `webmaster`. In the lab, a second Dex (its own client and its own address, with one local user named `admin`, and Orrby set to the accepted domain `orrby.test`) was refused, no account was made, the Journal said "Single sign-on refused for admin: name to link (taken or reserved)" (reason `to_link`), and **To link** listed "The SSO provider has “admin”. This name is reserved in Orrby: no account takes it. Change it at the source, or ignore it.", with only **Ignore**.

## SSO and Entra ID

Orrby never links two accounts by their name or their email. One exception (1.11.0): with the Entra ID component ([Connect Microsoft Entra ID](entra.md)), an Entra ID account that a sync created is linked at its first sign-in by the token's object id (`oid`), only when the issuer is the Entra ID tenant's, the `tid` is that tenant, the account is enabled and not gone, and neither the identity nor the account is linked yet. Each such link is in the journal (`directory.sso_linked_auto`). At every sign-in, the token's issuer, `tid` and `oid` must be the account's. With Entra ID set up, a person of the tenant without a synced account is refused, even when the SSO's access rule lets them in. Linking an account to an Entra ID row from **To link** removes all its SSO identities.

When the SSO application changes, an Entra ID account whose only identity of this issuer came from the old application is moved to the new one at its next sign-in, when the token's `tid` and `oid` are the account's. Each move is in the journal (`directory.sso_relinked_auto`).

With Entra ID, the sync is the door of the SSO: leave **Access group** and **Accepted domains** empty, and the button still shows. Orrby takes these settings only while Entra ID is added (or added by the same **Save**), and the SSO alone still lets nobody in by them. If Entra ID is in error or removed, the SSO's own door applies again to the people of the tenant ([The door of the SSO](entra.md#the-door-of-the-sso)). An Entra ID account has no **Link** or **Unlink** in **My account**: it links itself. The lines of the journal name the issuer, which contains the tenant's id, and never the `sub`, the `oid` or a token.

Not tried on a real Entra tenant: see [the first lines of the page](entra.md).

## Entra ID, Keycloak or Authentik

Only Dex was tried. What follows is what Orrby needs from any provider; the menus differ from one provider to the next.

- Make a client (an "app registration" in Entra ID, a "client" in Keycloak, a "provider" and an "application" in Authentik) for a web application, with a client secret, and the return address above.
- The issuer is the provider's OpenID Connect address, for example `https://login.microsoftonline.com/<tenant id>/v2.0` for Entra ID, `https://<host>/realms/<realm>` for Keycloak, `https://<host>/application/o/<application slug>/` for Authentik. Copy it exactly as the provider shows it: **Test** compares it, character by character, with what the provider announces.
- The provider must sign its tokens with RS, PS or ES (256, 384 or 512 bits). Orrby refuses the others: **Test** says "The provider does not sign its tokens with an accepted algorithm." Orrby always sends a PKCE challenge with the method S256; a provider that announces its PKCE methods without S256 makes **Test** say "The provider does not accept PKCE (S256)." (one that announces none is tried as it is).
- For an access group, the provider must send the person's groups in the ID token, in the claim named in **Groups claim**. Entra ID sends the groups' object IDs (not their names) once the app is set to include groups, so the access group is then the group's object ID; and when a person has too many groups, Entra ID leaves them out of the token, and Orrby refuses the sign-in (the Journal says "too many groups in the token (add the Entra ID component, which reads the groups through Microsoft Graph)": [Connect Microsoft Entra ID](entra.md) reads them through Graph instead, and makes an access group unnecessary). In Keycloak, a "Group Membership" mapper adds the claim. With Dex, Keycloak or Authentik, also add `groups` to **Requested scopes**: without it, the token carries no groups and every sign-in is refused. **Test** warns about it ("An access group is set, but the groups scope is not requested"), and the Journal gives the reason "the groups claim is missing from the token" (found in the trial of the update to 0.7.0, with Dex). Entra ID sends the groups without this scope and refuses a scope it does not know, so do not add it there. If your provider cannot send groups, use **Accepted domains**.
- The name of a new account comes from **Name claim**. When it is an email (Entra ID's `preferred_username` is often `alex@example.com`), Orrby drops the `@domain` part only for an accepted domain.

## If something does not work

The messages below are the ones seen in the lab.

| Message | Where | What it means | What to do |
| --- | --- | --- | --- |
| Orrby does not trust the provider's certificate: add its authority below. | **Test** | The provider's certificate comes from an authority Orrby does not know. Orrby shows who issued it and for which names (in the lab: `CN=Orrby Lab dex CA`, for `dex.orrby.test`, `localhost` and `127.0.0.1`). | Paste the certificate of that authority in **Certificate authority (PEM)**. |
| The provider does not answer at this address. | **Test** | Nothing answered: in the lab, Dex was stopped. | Check the issuer and that Orrby can reach the provider. |
| No client secret is saved. | **Test** | No secret is typed, and none is saved (or it was erased by a change of issuer). | Type the secret (with **Replace** when one is saved), then **Test** again. |
| No access group nor accepted domain: nobody can sign in. | **Test** | The SSO is closed. | Set an access group or an accepted domain. |
| Single sign-on did not work. If it keeps happening, tell your administrator. | sign-in page | Orrby refused the person: not in the access group, a domain not accepted, or a name to link. | Look at **Administration** > **Journal** and at **To link**. |
| Single sign-on did not work, for everyone, with an access group set | sign-in page | The token carries no groups: the scope `groups` is not requested (Dex, Keycloak, Authentik), or the provider is not set to send them. **Test** warns about it, and the Journal says "the groups claim is missing from the token" for each person. | Add `groups` to **Requested scopes**, or set the provider to send the groups claim. |
| The sign-in provider does not answer. Try again in a moment. | sign-in page, after the button | The provider did not answer when the person clicked the button (in the lab: Dex stopped, just after the settings were saved). Orrby's log says `"msg":"sso sign-in start failed","reason":"provider_unreachable"`. | Wait until the provider answers again, then click the button again. |
| The browser cannot reach the provider's address | the browser, after the button | The provider stopped answering at another moment. | Same: Orrby needs nothing; the next sign-in works once the provider is back. |

In the lab, with Dex stopped, the person who clicked the button came back to the sign-in page with the message above, never a page of JSON:

![The sign-in page, in French: a red band "Le fournisseur de connexion ne répond pas. Réessayez dans un instant." above the usual form](images/sso-unavailable.png)

With Dex stopped for 30 seconds, **Test** said "The provider does not answer at this address.", and the status gave the last refusal `provider_unreachable`. Once Dex was started again, alex signed in at the first try, without restarting Orrby.

## What it costs

Measured in the lab, on Linux amd64: the memory Orrby holds (RSS) at rest, 60 seconds after a start, with nobody signed in. Without the component: 52.5 MB. With the SSO and the directory component both set up and synced: 54.2 MB. The figure moves by a few MB from one start to the next ([what the directory costs](directory.md#what-it-costs)).

## What Orrby does not do

- It never makes an administrator from the SSO, and never reads groups from it, other than to check the access group.
- It does not ask the provider again after a sign-in, with one exception: an account without a password confirms a sensitive action at the provider (see below). A person taken out of the access group, or disabled at the provider, can no longer sign in through it, but keeps their open sessions (up to 24 hours, or 30 days with "Stay signed in") and their API tokens, which have no end unless one was set. To cut them, disable their account in **Administration** > **Users**.
- Removing the component disables no one either: the accounts it created keep their open sessions and their API tokens. Disable the accounts that must lose their access before removing it.
- It never links two accounts by their name or their email.
