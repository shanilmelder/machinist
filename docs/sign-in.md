# Signing in, linked accounts and invites

People sign in to Machinist with an email address and password, with GitHub, with Microsoft,
or with any of these. An admin invites them from **Settings → Members**. Each person can then link
their other accounts on **My Account**: GitHub and Microsoft to sign in with, and personal
access tokens for GitHub and Azure DevOps so their own jobs act as them, and turn on
[two-factor authentication](#two-factor-authentication) with an authenticator app.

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

## Two-factor authentication

Each person can make signing in ask for a six-digit code from an authenticator app on their
phone, such as Google Authenticator, Microsoft Authenticator, 1Password or Authy. It needs
`MACHINIST_SECRET_KEY` on the control plane, which encrypts each person's authenticator secret;
without it, My Account says two-factor authentication is off.

1. On **My Account → Two-factor authentication**, choose **Set up**.
2. Scan the QR code with the app, or type the key shown beside it.
3. Enter the code the app shows, and choose **Turn on**.
4. Save the ten recovery codes Machinist shows next: copy them or download them as a file.
   Machinist shows them only once. Each signs you in once, in place of a code, if you lose your
   phone.

Turning it on signs you out of your other browsers. From then on, every way you sign in asks
for a code after your password, GitHub or Microsoft sign-in, and so does a password reset
link. A code works once; five wrong codes, or ten minutes without one, end the sign-in.
A workspace token sign-in asks for no code: a token is a secret of its own.

On My Account you can make **New recovery codes** in place of all the old ones, or **Turn off**
two-factor authentication. Each takes a code from the app or a recovery code.

### Require it of everyone

An admin chooses **Require** under **Settings → Members → Two-factor authentication**. They
must use an authenticator app themselves first. From then on, anyone signed in without an
app sees only **Set up two-factor authentication** until they set one up and save their
recovery codes; everything else answers `403` with `"two_factor_setup_required": true`.
Nobody can turn their own off while it is required: to move it to a new phone, an admin resets
it, and they set it up again at their next visit. Workspace tokens are never held back.
**Stop requiring** makes it each person's choice again. Without `MACHINIST_SECRET_KEY` the
rule cannot be turned on, and holds nobody back.

### Lost phones

Someone who lost both their phone and their recovery codes asks an admin, who chooses
**Reset 2FA** on their row in **Settings → Members**, or runs:

```sh
machinist user reset-two-factor ada@example.com
```

They then sign in without a code, and can set up an app again. Members who use two-factor
authentication carry a **2FA** badge in Settings → Members. If `MACHINIST_SECRET_KEY` is lost
or changed, Machinist cannot check app codes any more: people sign in with a recovery code and
set up their app again, or an admin resets them.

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
