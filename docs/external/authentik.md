# Authentik and LDAP

The API needs two things from [Authentik](https://goauthentik.io): an OAuth2/OpenID provider, which issues the SPA's access tokens, and an LDAP outpost, which every caller must exist in. How tokens are checked, and how users come from LDAP, is in [Authentication and users](../configuration/authentication.md).

## OpenID provider

Authentik 2025.10 or later is needed: earlier versions leave the `scope` claim out of access tokens, which the API tells them from ID tokens by, so nobody could sign in.

1. Create an **OAuth2/OpenID Provider** with these settings:
   - **Client type:** `Public` (the SPA cannot keep a secret).
   - **Redirect URIs:** your SPA's callback URL(s).
   - **Signing Key:** select a certificate. Without one, Authentik signs with HS256 using the client secret, and this API rejects those tokens.
   - **Scopes:** `openid`, `profile`, `email`. The default `profile` mapping includes `groups`.
   - **Access token validity:** at most `OIDC_MAX_TOKEN_LIFETIME` (24 hours). Keep it to minutes: the SPA renews its tokens.
   - **Subject mode:** one that makes `sub` the user's LDAP `entryUUID` (`LDAP_ID_ATTR`), the user's directory ID in the API. Static tokens belong to the `sub`, and token management refuses a sign-in whose `sub` is not the caller's directory ID.
2. Create an **Application** that uses this provider.
3. Set the provider's **Back-Channel Logout URL** to `https://<api-host>/auth/backchannel-logout`.
4. Copy the provider's **OpenID Configuration Issuer** (e.g. `https://auth.example.com/application/o/<slug>/`) into `OIDC_ISSUER` and the **Client ID** into `OIDC_CLIENT_ID`.

Tokens of other Authentik applications are accepted when their issuers are listed in `OIDC_TRUSTED_ISSUERS` (full access) or `OIDC_READONLY_ISSUERS` (GET only), see [How auth works](../configuration/authentication.md#how-auth-works).

## LDAP outpost

Create an **LDAP Provider** plus outpost, and a service account with permission to search the directory. Its DN looks like `cn=<svc>,ou=users,dc=ldap,dc=goauthentik,dc=io`. Set `LDAP_BIND_DN`/`LDAP_BIND_PASSWORD` and `LDAP_BASE_DN` (e.g. `dc=ldap,dc=goauthentik,dc=io`), and check that the attribute defaults (`LDAP_*_ATTR`, `LDAP_USER_FILTER`) match your outpost.

For `ldaps://` or StartTLS (`LDAP_STARTTLS`) with a private CA, mount the CA certificate and point `LDAP_CA_CERT_FILE` at it. All `LDAP_*` variables are in [Environment variables](../configuration/environment.md).

## Admin group

Set `ADMIN_GROUP` to an LDAP group. Its members manage user functions and grant permissions; until they have created user functions, nobody else can sign in (see [Permissions and user functions](../runtime/permissions.md)).
