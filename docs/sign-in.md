# Signing in, linked accounts and invites

People sign in to Machinist with an email address and password, with GitHub, with Microsoft,
or with any of these, or through Auth0 alone ([Sign in with Auth0](#sign-in-with-auth0)). An admin invites them from **Settings → Members**. Each person can then link
their other accounts on **My Account**: GitHub and Microsoft to sign in with, and personal
access tokens for GitHub and Azure DevOps so their own jobs act as them.

## Invite someone

On **Settings → Members**, enter a GitHub login or an email address and pick a role.

- **By email**: Machinist emails the link when it can send mail. If it has no mail server yet,
  the page asks for one right there (see [Invite emails](#invite-emails)). Either way, the
  link is also shown once to copy. The person opens it and either chooses a password, and
  signs in with the invite's address from then on, or signs in with any account, GitHub or
  Microsoft, even if its email differs from the invite's address. The link itself is the
  proof.
- **By GitHub login**: only that GitHub account can accept, through the link or simply by
  signing in.

Without the link, an email invite is accepted only by a GitHub account with that address
verified. Invite links work once and expire after seven days; **Regenerate** makes a new one
and ends the old one.

## Sign in with an email and password

Turn it on in `config.yaml`, and restart:

```yaml
auth:
  password:
    enabled: true
```

It needs `server.public_url`, like the other ways to sign in. Then:

1. An admin invites someone **by email** on **Settings → Members**.
2. They open the link, enter their name, and choose a password of at least 12 characters.
   They sign in with the invite's address from then on.
3. On **My Account** they link GitHub and Azure DevOps with personal access tokens (see
   [Linked accounts](#linked-accounts)), even when those accounts use another email.

Members who already sign in with GitHub or Microsoft can add a password on **My Account** too,
with an address of their choosing that no other member signs in with.

To bootstrap a Machinist where nobody signs in with GitHub or Microsoft, make the first admin's
invite from the command line, and open the link it prints:

```sh
machinist invite create --email you@example.com --role admin
```

Passwords are stored as PBKDF2-SHA256 hashes (600,000 iterations, a random salt each). A wrong
email and a wrong password get the same answer, in the same time. Each address gets five
sign-in attempts, then one more every three minutes, on top of the limit for each network
address.

### Forgotten passwords

When Machinist can send mail (see [Invite emails](#invite-emails)), the sign-in page offers
**Forgot password?**, which emails a link that works once, for an hour. The page says the same
whether or not the address has an account. Without mail, an admin makes the link:

```sh
machinist user reset-password you@example.com
```

Setting a new password, through a link or on **My Account**, signs the member out of their
other browsers. Changing it on **My Account** needs the current one.

## Sign in with Microsoft

Microsoft sign-in takes work accounts in Microsoft Entra ID, and personal Microsoft accounts
too if you allow them.

1. In the [Microsoft Entra admin center](https://entra.microsoft.com), go to
   **App registrations → New registration**.
   - **Supported account types**: *Accounts in any organizational directory and personal
     Microsoft accounts* (or *any organizational directory* for work accounts only).
   - **Redirect URI**: *Web*, `https://<your Machinist>/auth/microsoft/callback`, the same
     address as `server.public_url`.
2. Under **Certificates & secrets**, add a client secret and copy its **Value**. Note when it
   expires: sign-in stops working then until you add a new one.
3. Under **API permissions**, keep only Microsoft Graph's delegated `openid`, `profile` and
   `email`. Remove `User.Read`.
4. Give the control plane the app's **Application (client) ID** and the secret:

   ```sh
   MICROSOFT_OAUTH_CLIENT_ID=<application (client) ID>
   MICROSOFT_OAUTH_CLIENT_SECRET=<secret value>
   ```

5. Turn it on in `config.yaml`, and restart:

   ```yaml
   auth:
     microsoft:
       enabled: true
       tenants: [<your company's tenant ID>]   # optional
   ```

`tenants` limits sign-in to accounts from those directories. Add
`9188040d-6c67-4c5b-b112-36a304b66dad` to let personal Microsoft accounts in. With one work
tenant listed, Microsoft itself shows only that organization's sign-in. Without `tenants`,
anyone with a Microsoft account can try to sign in, but only an invite lets them in.

The app registration can live in any tenant, including one of your own. A company that
allows only verified or admin-approved apps will show **Need admin approval** the first time
its people sign in; an admin of that company approves the app once for everyone. The
*unverified* label on the sign-in prompt is expected: only Microsoft's publisher verification,
which needs a Microsoft partner account, removes it.

Machinist knows a Microsoft account by its directory and object IDs, which never change, not
by its email.

## Sign in with Auth0

With Auth0 on, people sign in to Machinist through your Auth0 tenant alone, and Auth0 decides
what they may do: their role, and the teams they are in if you want it to. Machinist still lets
in only people an admin invited, and an admin can still disable anyone.

1. In the Auth0 Dashboard, go to **Applications → Create Application** and choose **Regular Web
   Application**. In its **Settings**:
   - **Allowed Callback URLs**: `https://<your Machinist>/auth/auth0/callback`, the same address
     as `server.public_url`.
   - **Allowed Logout URLs**: `https://<your Machinist>/`. Signing out of Machinist signs out
     of Auth0 too, and Auth0 then sends the browser back here.
   - Note the **Domain**, **Client ID** and **Client Secret**.
2. Under **User Management → Roles**, make a role for each Machinist role you hand out, such as
   `machinist-admin`, `machinist-member` and `machinist-viewer`, and give people theirs.
3. Under **Actions → Triggers → post-login**, add an Action that puts the roles in the ID
   token, and, if Auth0 should decide teams too, the teams:

   ```js
   exports.onExecutePostLogin = async (event, api) => {
     api.idToken.setCustomClaim("https://machinist/roles", event.authorization?.roles ?? []);
     // Optional: the Machinist teams, by name or label, the person is in.
     api.idToken.setCustomClaim("https://machinist/teams", event.user.app_metadata?.machinist_teams ?? []);
   };
   ```

   Auth0 leaves custom claims out of ID tokens unless their names are URLs like these.
4. Give the control plane the application's credentials:

   ```sh
   AUTH0_CLIENT_ID=<client ID>
   AUTH0_CLIENT_SECRET=<client secret>
   ```

5. Turn it on in `config.yaml`, turn the other sign-ins off, and restart:

   ```yaml
   auth:
     bootstrap_admin: email:<your email>   # only for a new Machinist
     auth0:
       enabled: true
       domain: acme.eu.auth0.com            # or your custom domain
       roles:                               # Auth0 role -> Machinist role
         machinist-admin: admin
         machinist-member: member
         machinist-viewer: viewer
       teams_claim: https://machinist/teams # optional
   ```

Opening Machinist without a session goes straight to Auth0's login page, and back to the page
you asked for once you sign in. Machinist shows its own sign-in page only to say why a sign-in
did not work, with a button to try again.

Auth0 is the only way in: Machinist refuses to start with `auth.github`, `auth.microsoft` or
`auth.password` on beside it. Add GitHub, Microsoft or passwords as connections in Auth0
instead. People can still add GitHub and Azure DevOps tokens on **My Account** for their jobs.

**Roles.** Each sign-in reads the roles claim (`roles_claim`, by default
`https://machinist/roles`), maps it through `roles` and gives the person the greatest role it
yields. Without `roles`, Auth0 roles named `admin`, `member` and `viewer` count as those. Someone
Auth0 gives no Machinist role cannot sign in. **Settings → Members** shows roles but does not
change them, and invites ask only for an email address.

**Teams.** With `teams_claim` set, each sign-in puts the person in exactly the Machinist teams
the claim names, by name or label, and takes them out of the rest; no claim means no teams.
Make each team in **Settings → Teams** first: names of no team are skipped. **Settings → Teams**
then shows members but does not change them. Without `teams_claim`, teams stay Machinist's.

**When changes apply.** Roles and teams change at a person's next sign-in. A Machinist session
lasts up to 30 days, or 7 without use, so to take someone's access away now, disable them on
**Settings → Members** as well as in Auth0.

**Who gets in.** An Auth0 sign-in is let in when it is:

- the Auth0 account of a member, from an earlier sign-in;
- for the one member whose email is the account's, verified by Auth0, and who has no Auth0
  account yet. Moving a Machinist to Auth0 keeps everyone's history this way;
- for `bootstrap_admin` (`email:<address>`), the first time, with that email verified. The
  role is still Auth0's: give that person an admin role;
- through an email invite's link, with any address, or for a pending email invite to the
  account's verified email.

Machinist knows an Auth0 account by its user ID (`sub`), which never changes, not by its email.

### Keep people in Auth0

With `manage_users`, Auth0 holds everyone's account and Machinist is where you manage them.
**Settings → Members** works as it always has, and each change goes to Auth0:

- **Inviting** someone makes their Auth0 user in `connection` (by default
  `Username-Password-Authentication`), gives it the Auth0 role for the role you chose, and emails
  them a link to choose a password, which then opens the invite. Someone whose email already
  has an Auth0 user, such as a Google sign-in, is given the role and simply signs in.
- **Revoking** an invite removes the Auth0 user it made, if they never signed in, or takes the
  Machinist role away from a user they already had.
- **Changing a role** replaces the person's Machinist role in Auth0; **disabling** blocks them
  in Auth0 too. With `teams_claim`, **Settings → Teams** writes each person's teams, by name, to
  `app_metadata.machinist_teams`, which the Action above puts in the token.
- When Auth0 refuses a change, Machinist makes none and says why.

Machinist still keeps a row for each person, which their jobs, runners and tokens belong to; it
is made when they accept their invite. Changes reach someone signed in at their next sign-in.

To set it up, on top of the steps above:

1. In the application's **Advanced Settings → Grant Types**, turn on **Client Credentials**.
2. Under **Applications → APIs → Auth0 Management API → Machine To Machine Applications**,
   authorize the application with these permissions: `read:users`, `create:users`,
   `update:users`, `delete:users`, `read:roles`, `create:role_members`, `delete:role_members`
   and `create:user_tickets`.
3. Map each Machinist role to exactly one Auth0 role, and turn it on:

   ```yaml
   auth:
     auth0:
       enabled: true
       domain: acme.eu.auth0.com
       manage_users: true
       roles: { machinist-admin: admin, machinist-member: member, machinist-viewer: viewer }
       teams_claim: https://machinist/teams   # optional
       # management_domain: acme.eu.auth0.com # only when domain is a custom domain
   ```

**Moving your members.** Members from before Auth0 have no Auth0 user. **Settings → Members**
says how many, and **Move to Auth0** gives each of them one with their role and teams, or uses
the Auth0 user their email already has, and links it to them, so they keep their jobs, runners
and settings. Anyone new to Auth0 is emailed a link to choose a password; without a mail
server, the page shows the link to send. A member with no email address, or who is disabled, is
left as they are. Your own session keeps working through the switch, so you can sign in to
Machinist as you do today, turn Auth0 on, and then move everyone, yourself included.

## Linked accounts

**My Account → Sign-in and linked accounts** lists your password, GitHub, Microsoft and Azure
DevOps.

- **Email and password**: set one, change it or remove it. You can remove it only while you
  have another way to sign in.
- **GitHub** and **Microsoft**: **Link** signs in to that account and adds it to yours, so you
  can sign in with either. An account can belong to only one member. You can unlink one only
  while you have another way to sign in.
- **GitHub token**: **Add token** takes a
  [fine-grained personal access token](https://github.com/settings/personal-access-tokens/new)
  for the repositories Machinist works on, with **Contents**, **Pull requests** and **Issues**
  (Read & write). Machinist asks GitHub whose token it is and keeps it encrypted. If you have
  no GitHub account linked yet, that account is linked too, so issues you open are yours and
  you can sign in with GitHub when it is on. From then on your jobs on GitHub use your token,
  in place of any GitHub App, so their commits and pull requests are yours.
- **Azure DevOps**: **Add token** takes the organization and a personal access token from
  that organization's *Personal access tokens* page, with **Code (Read & write)** and **Work
  Items (Read & write)**. Machinist asks that organization who the token belongs to, then keeps
  it encrypted. Working in several organizations, you add a token for each with **Add
  organization**: each is a different account, and each organization's line has its own
  **Unlink**. From then on:
  - your jobs on Azure Repos sign in with your token alone, so their pull requests and
    comments appear as you (see [A token for each person](azure-devops.md#a-token-for-each-person));
  - work items you tag on [Azure Boards](azure-devops.md#azure-boards) start jobs that are
    yours, on your runner if you have one.

  When the token expires, add a new one.

Both token forms take an optional **account email**: the email of the GitHub or Azure DevOps
account, when it is not the one you sign in to Machinist with. It is a check, not a claim:
Machinist asks the provider which account the token belongs to, and refuses the token if that
account does not have the email. It catches a token copied from the wrong account. For GitHub,
the token needs the **Email addresses** (Read) account permission for the check; leave the
email empty otherwise.

Linking tokens needs a key to encrypt them. Set it on the control plane:

```sh
MACHINIST_SECRET_KEY=$(openssl rand -base64 32)
```

Keep the key with your other secrets. Without it, Machinist cannot open the tokens it holds,
and everyone adds theirs again. A copy of the database alone reveals no token.

## Invite emails

Machinist sends invite links by email once it has a mail server. Set one up either way:

- **In the web app**: the first time an admin invites someone by email, **Settings → Members**
  asks for the server, then sends the invite. The password is kept encrypted, so this needs
  `MACHINIST_SECRET_KEY`. To change the server later, use `PUT /api/v1/settings/email`
  (see [Configuration](configuration.md)).
- **In `config.yaml`**, which takes precedence and is changed only there:

  ```yaml
  email:
    smtp_host: smtp.office365.com
    smtp_port: 587                       # STARTTLS; 465 for TLS from the start
    from: "Machinist <machinist@example.com>"
    username: machinist@example.com      # password in MACHINIST_SMTP_PASSWORD
  ```

Machinist sends only over TLS: on any port but 465 the server must offer STARTTLS, or nothing
is sent. Many providers need an app password rather than the account's own. If a message
cannot be sent, the invite is still made, and the page shows its link to copy and why the email
failed.
