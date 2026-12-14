# Signing in, linked accounts and invites

People sign in to Machinist with GitHub, with Microsoft, or with both. An admin invites them
from **Settings → Team**. Each person can then link their other accounts on **My Account**:
GitHub and Microsoft to sign in with, and Azure DevOps for their own jobs and work items.

## Invite someone

On **Settings → Team**, enter a GitHub login or an email address and pick a role.

- **By email**: Machinist emails the link when it can send mail. If it has no mail server yet,
  the page asks for one right there (see [Invite emails](#invite-emails)). Either way, the
  link is also shown once to copy. The person opens it and signs in with any account, GitHub
  or Microsoft, even if its email differs from the invite's address. The link itself is the
  proof.
- **By GitHub login**: only that GitHub account can accept, through the link or simply by
  signing in.

Without the link, an email invite is accepted only by a GitHub account with that address
verified. Invite links work once and expire after seven days; **Regenerate** makes a new one
and ends the old one.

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

## Linked accounts

**My Account → Linked accounts** lists GitHub, Microsoft and Azure DevOps.

- **GitHub** and **Microsoft**: **Link** signs in to that account and adds it to yours, so you
  can sign in with either. An account can belong to only one member. You can unlink one only
  while you have another way to sign in.
- **Azure DevOps**: **Add token** takes a personal access token from your organization's
  *Personal access tokens* page, with **Code (Read & write)** and **Work Items (Read & write)**.
  Machinist asks Azure DevOps who the token belongs to, then keeps it encrypted. From then on:
  - your jobs on Azure Repos sign in with your token alone, so their pull requests and
    comments appear as you (see [A token for each person](azure-devops.md#a-token-for-each-person));
  - work items you tag on [Azure Boards](azure-devops.md#azure-boards) start jobs that are
    yours, on your runner if you have one.

  When the token expires, add a new one.

Linking Azure DevOps tokens needs a key to encrypt them. Set it on the control plane:

```sh
MACHINIST_SECRET_KEY=$(openssl rand -base64 32)
```

Keep the key with your other secrets. Without it, Machinist cannot open the tokens it holds,
and everyone adds theirs again. A copy of the database alone reveals no token.

## Invite emails

Machinist sends invite links by email once it has a mail server. Set one up either way:

- **In the web app**: the first time an admin invites someone by email, **Settings → Team**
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
