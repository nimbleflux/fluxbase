---
title: "Authentication"
description: Implement JWT-based authentication in Fluxbase with email/password, magic links, OAuth providers, anonymous auth, and two-factor authentication (TOTP).
---

Fluxbase provides JWT-based authentication with support for email/password, magic links, OAuth, anonymous auth, and two-factor authentication.

## Features

- Email/password authentication
- Magic links (passwordless)
- OAuth providers (Google, GitHub, Microsoft, etc.)
- Anonymous authentication
- Two-factor authentication (TOTP)
- Password reset flows

## Configuration

Configure authentication in your config file or via environment variables:

```yaml
auth:
  jwt_secret: "your-secret-key"
  jwt_expiry: 1h
  refresh_expiry: 2160h # 90 days (sliding — refresh tokens rotate on every refresh)
  password_min_length: 12
  bcrypt_cost: 12
  signup_enabled: true
  magic_link_enabled: false
```

:::note
Access tokens (`jwt_expiry`, default `1h`) are the only credentials accepted as
`Authorization: Bearer` values on API routes. Refresh tokens are only valid at
the refresh endpoint — presenting one as a Bearer credential returns `401`.
:::

### Password Requirements

Default requirements:

- Minimum 12 characters
- Maximum 72 characters (bcrypt limit)

Optional requirements (configurable):

- Uppercase letters
- Lowercase letters
- Digits
- Special characters

## Installation

```bash
npm install @nimbleflux/fluxbase-sdk
```

## Quick Start

```typescript
import { createClient } from "@nimbleflux/fluxbase-sdk";

const client = createClient("http://localhost:8080", "your-anon-key");

const { data, error } = await client.auth.signUp({
  email: "user@example.com",
  password: "SecurePassword123",
  options: {
    data: {
      name: "John Doe",
      avatar_url: "https://...",
    },
  },
});
if (error) throw error;

const { data: signInData, error: signInError } = await client.auth.signIn({
  email: "user@example.com",
  password: "SecurePassword123",
});
if (signInError) throw signInError;

const { data: currentUser, error: userError } =
  await client.auth.getCurrentUser();
if (userError) throw userError;

const { error: signOutError } = await client.auth.signOut();
if (signOutError) throw signOutError;
```

## Core Authentication Methods

| Method                | Purpose                  | Parameters                           |
| --------------------- | ------------------------ | ------------------------------------ |
| `signUp()`            | Create new account       | `email`, `password`, `options.data?` |
| `signIn()`            | Sign in with credentials | `email`, `password`                  |
| `signOut()`           | End current session      | None                                 |
| `getCurrentUser()`    | Get authenticated user   | None                                 |
| `getSession()`        | Get session details      | None                                 |
| `sendPasswordReset()` | Request password reset   | `email`                              |
| `resetPassword()`     | Confirm password reset   | `token`, `newPassword`               |

**Example:**

```typescript
const { data, error } = await client.auth.signUp({
  email: "user@example.com",
  password: "SecurePassword123",
  options: {
    data: {
      name: "John Doe",
      role: "developer",
    },
  },
});
if (error) throw error;

const { data: signInData, error: signInError } = await client.auth.signIn({
  email: "user@example.com",
  password: "SecurePassword123",
});
if (signInError) throw signInError;

const { data: currentUser, error: userError } =
  await client.auth.getCurrentUser();
if (userError) throw userError;

const { error: signOutError } = await client.auth.signOut();
if (signOutError) throw signOutError;
```

## Password Reset

```typescript
const { error } = await client.auth.sendPasswordReset("user@example.com");
if (error) throw error;

const { error: resetError } = await client.auth.resetPassword(
  "reset-token-from-email",
  "NewSecurePassword123",
);
if (resetError) throw resetError;
```

By default the email links to `<public base URL>/auth/reset-password?token=<token>`. To send
the user to your own page, pass `redirectTo` (`resetPasswordForEmail` takes the same option):

```typescript
await client.auth.sendPasswordReset("user@example.com", {
  redirectTo: "https://app.example.com/reset-password",
});
// The email links to https://app.example.com/reset-password?token=<token>
```

:::caution[Where a reset link may lead]
The link carries the token that sets a new password, so its origin has to be one the
server may send that token to:

- the public base URL (`FLUXBASE_PUBLIC_BASE_URL`, or `FLUXBASE_BASE_URL` when that is unset),
- any entry of `cors.allowed_origins` (a `*` entry grants nothing here),
- any entry of `auth.allowed_redirect_origins`.

Anything else is rejected with `400 REDIRECT_URL_NOT_ALLOWED`. The comparison is on the exact
origin — scheme, host and port — so list each origin your front end is served from.
`auth.allowed_redirect_origins: ["*"]` restores allowing any origin, which lets anyone have a
reset link mailed to a host of their choosing.
:::

## Magic Links

```typescript
const { error } = await client.auth.sendMagicLink("user@example.com");
if (error) throw error;
```

## OAuth / Social Login

**Supported providers:** Google, GitHub, Microsoft, Apple, GitLab, Bitbucket, Facebook, Twitter/X, LinkedIn

**Configuration (config file):**

```yaml
oauth_providers:
  - name: google
    client_id: "your-client-id"
    client_secret: "your-client-secret"
    # Optional: additional allowed callback URLs beyond the default
    # ({base_url}/api/v1/auth/oauth/google/callback)
    redirect_urls:
      - "https://custom-domain.com/api/v1/auth/oauth/google/callback"
```

**Configuration (Admin API):**

OAuth providers managed through the admin API or dashboard accept a list of
redirect URLs via `redirect_urls`. The first URL is the default used when
initiating a login; every URL in the list must also be registered with the
OAuth provider. The legacy single `redirect_url` field remains supported and is
treated as a single-element list (in responses it mirrors the first entry of
`redirect_urls`).

```typescript
// Create a provider with multiple callback URLs (e.g., multiple domains)
await client.admin.oauth.providers.createProvider({
  provider_name: "google",
  display_name: "Google",
  enabled: true,
  client_id: "your-client-id",
  client_secret: "your-client-secret",
  redirect_urls: [
    "https://app.example.com/api/v1/auth/oauth/google/callback",
    "https://custom-domain.com/api/v1/auth/oauth/google/callback",
  ],
  scopes: ["openid", "email", "profile"],
  is_custom: false,
});
```

:::note[Allowlist enforcement]
When an SDK passes an explicit `redirect_uri` to
`/api/v1/auth/oauth/:provider/authorize` or the callback, it must exactly match
one of the provider's configured redirect URLs (relative paths are resolved
against the server base URL); otherwise the request is rejected with
`400 INVALID_REDIRECT_URI`. Requests without an explicit `redirect_uri` always
use the first configured URL.
:::

:::note[Verified emails required]
OAuth/OIDC sign-in and account linking require the provider to assert the
email as verified. When a provider returns an unverified email, Fluxbase will
not use it to link to (or take over) an existing account with the same email —
the callback is rejected with `403 EMAIL_NOT_VERIFIED`. Unknown or absent
`email_verified` claims are treated as unverified.
:::

**Usage:**

```typescript
const { data, error } = await client.auth.getOAuthUrl("google", {
  redirect_to: "http://localhost:3000/dashboard",
});
if (error) throw error;
if (data) window.location.href = data.url;
```

## Anonymous Authentication

Two mechanisms, for different needs:

**Anonymous sign-in** (`signInAnonymously`, Supabase parity) creates a real
user identity without email or password — useful for guest flows that need RLS-
scoped storage before the user signs up. The identity carries a synthetic
email (`anon-…@anonymous.invalid`, cannot receive mail) and the session's JWT
carries role `authenticated` plus an `is_anonymous` claim (the claim survives
refreshes; RLS policies can read it from the JWT's `app_metadata.is_anonymous`).

Converting the guest into a permanent account (Supabase parity):
`updateUser({ email, password })` — the synthetic email is replaced, the
`is_anonymous` marker is cleared (the claim disappears on the next refresh),
and the account is verified when the instance does not require email
verification. Setting only the email keeps the identity anonymous: without a
password there is no credential upgrade.

```typescript
const { data, error } = await client.auth.signInAnonymously({
  data: { guest: true }, // optional user metadata
});

// Later, upgrade the guest into a real account:
const { error: convError } = await client.auth.updateUser({
  email: "guest@example.com",
  password: "Guest-Passw0rd!",
});
```

Disabled with `FLUXBASE_AUTH_ANONYMOUS_SIGNIN_ENABLED=false` (enabled by
default, like Supabase); the endpoint is rate-limited like signup.

**Key-based anonymous access** is the separate, unauthenticated mechanism:
requests carrying only the publishable/anon client key run as the `anon` role,
scoped by RLS policies written for that role. No identity is created.

## Two-Factor Authentication

```typescript
const { data: setupData, error: setupError } = await client.auth.setup2FA();
if (setupError) throw setupError;
const { id, type, totp } = setupData;

const { error: verifyError } = await client.auth.verify2FA({
  mfa_token: "mfa-token-from-signin",
  code: "123456",
});
if (verifyError) throw verifyError;

const { data: signInData, error: signInError } = await client.auth.signIn({
  email,
  password,
});
if (signInError) throw signInError;
if (signInData.requires_2fa) {
  // The sign-in response carries a short-lived mfa_token (valid 5 minutes)
  // bound to this password-verified attempt. POST /auth/2fa/verify requires it.
  const { error: codeError } = await client.auth.verify2FA({
    mfa_token: signInData.mfa_token,
    code: "123456",
  });
  if (codeError) throw codeError;
}

await client.auth.disable2FA("current-password");
```

:::note[2FA challenge tokens]
When 2FA is enabled, a successful sign-in returns
`{ "requires_2fa": true, "mfa_token": "...", ... }` instead of session tokens.
`POST /api/v1/auth/2fa/verify` requires that `mfa_token` (the legacy `user_id`
body field is ignored — the user is identified from the signed token). TOTP
codes have replay protection: once a code is consumed, the same code cannot be
accepted again within its validity window.
:::

## Deleting Your Own Account

Authenticated app users can hard-delete their own account:

```
DELETE /api/v1/auth/account
Content-Type: application/json

{ "password": "current-password" }
```

- The JSON body is optional; `password` is **required** when the account has a
  password credential (OAuth-only users may omit the body entirely).
- Responses: `204` on success, `401` unauthenticated, `403` wrong/missing
  password, `500` on failure.
- The operation revokes all sessions, blacklists every token issued for the
  user (a user-wide revocation), deletes knowledge-base documents owned via
  `metadata.user_id` and storage object metadata rows owned by the user, then
  deletes the `auth.users` row (tenant-schema `ON DELETE CASCADE` foreign keys
  fire at this point).
- Not cleaned up automatically: provider-side storage bytes (local disk/S3
  objects) and tenant tables without a foreign-key cascade to `auth.users` —
  those remain your responsibility.
- Rate limited to 5 requests per 15 minutes by default.

## Session Management

Session management (listing, revoking sessions) is available through the Admin API, not the client SDK.

## Token Refresh

Tokens are automatically refreshed by the SDK. Manual refresh:

```typescript
const { data, error } = await client.auth.refreshSession();
if (error) throw error;
```

## Auth State Changes

```typescript
const { data: listener } = client.auth.onAuthStateChange((event, session) => {
  if (event === "SIGNED_IN") {
    console.log("User signed in:", session.user);
  }
});

listener.subscription.unsubscribe();
```

## User Metadata

User metadata is stored during signup and can be updated at any time. Fluxbase uses a Supabase-compatible structure where metadata is passed via `options.data`.

```typescript
const { data, error } = await client.auth.signUp({
  email: "user@example.com",
  password: "SecurePassword123",
  options: {
    data: {
      name: "John Doe",
      avatar_url: "https://...",
      preferences: { theme: "dark" },
    },
  },
});
if (error) throw error;

const { error: updateError } = await client.auth.updateUser({
  data: { name: "John Doe", avatar_url: "https://..." },
});
if (updateError) throw updateError;

const { error: emailError } = await client.auth.updateUser({
  email: "newemail@example.com",
});
if (emailError) throw emailError;

const { error: passwordError } = await client.auth.updateUser({
  password: "NewPassword123",
});
if (passwordError) throw passwordError;
```

## client keys

```typescript
const { key, id } = await client.management.clientKeys.create({
  name: "Production API",
  expires_in: 86400 * 365,
});

const adminClient = createClient("http://localhost:8080", "your-api-key");

const keys = await client.management.clientKeys.list();
await client.management.clientKeys.revoke(key_id);
```

## Service Keys (Admin)

Service keys bypass Row-Level Security. Use only in backend services.

```typescript
const adminClient = createClient(
  "http://localhost:8080",
  process.env.FLUXBASE_SERVICE_ROLE_KEY,
);

// Bypasses RLS
const allUsers = await adminClient.from("users").select("*");
```

**Security:** Store in secrets management, use environment variables, never expose in client code.

## REST API

For direct HTTP access without the SDK, see the [API Reference](/api/sdk/classes/fluxbaseauth/).

## Reference

### JWT Token Structure

Access tokens contain:

```json
{
  "user_id": "uuid",
  "email": "user@example.com",
  "role": "authenticated",
  "session_id": "uuid",
  "token_type": "access",
  "iss": "fluxbase",
  "sub": "user-id",
  "iat": 1698307200,
  "exp": 1698308100
}
```

### User Roles

- `anonymous` - Guest users (limited access)
- `authenticated` - Logged-in users
- `service_role` - Admin/backend services (bypass RLS)

Configure role-based access with Row-Level Security policies.

### Authentication Flow

When a request includes a JWT token, Fluxbase validates it and injects user context for use by edge functions, RLS policies, and other services:

```mermaid
sequenceDiagram
    participant Client
    participant Fluxbase
    participant JWT
    participant Handler
    participant Database

    Client->>Fluxbase: HTTP Request + JWT Token
    Fluxbase->>JWT: Validate JWT
    JWT-->>Fluxbase: User Context (id, email, role)

    alt JWT Valid
        Fluxbase->>Handler: Inject User Context<br/>(x-user-id, x-user-email headers)
        Handler->>Database: Query with RLS<br/>(current_setting('app.user_id'))
        Database-->>Handler: Filtered Results
        Handler-->>Fluxbase: Response
        Fluxbase-->>Client: HTTP Response
    else JWT Invalid
        Fluxbase-->>Client: 401 Unauthorized
    end
```

**Flow explanation:**

1. **Client sends request** with JWT token in `Authorization: Bearer <token>` header
2. **Fluxbase validates JWT** using the configured secret key
3. **User context extracted** from token payload (user_id, email, role)
4. **Context injected** into request:
   - Headers: `x-user-id`, `x-user-email` (available to edge functions)
   - PostgreSQL settings: `app.user_id`, `app.user_email` (available to RLS policies)
5. **Handler processes request** with user context available
6. **Database queries respect RLS** policies using `current_setting('app.user_id')`
7. **Response returned** to client

This flow ensures that user identity is consistently available throughout the request lifecycle, enabling secure data access control via Row-Level Security policies.

## Enterprise Authentication

Fluxbase supports enterprise-grade authentication methods:

### SAML SSO

Configure SAML 2.0 Single Sign-On for enterprise authentication with providers like Okta, Azure AD, OneLogin, and more.

**See:** [SAML SSO Guide](/guides/saml-sso/) for complete setup instructions.

### OAuth Providers & OIDC

Configure OAuth 2.0 and OpenID Connect authentication with social providers and enterprise IdPs.

**See:** [OAuth Providers Guide](/guides/oauth-providers/) for provider-specific setup instructions.

## CAPTCHA Integration

Protect your authentication flows from automated attacks with CAPTCHA verification.

Fluxbase supports multiple CAPTCHA providers:

| Provider                 | Description                        |
| ------------------------ | ---------------------------------- |
| **Cloudflare Turnstile** | Invisible CAPTCHA, user-friendly   |
| **Google reCAPTCHA v2**  | Classic "I'm not a robot" checkbox |
| **Google reCAPTCHA v3**  | Invisible CAPTCHA, score-based     |
| **hCaptcha**             | Privacy-focused CAPTCHA            |
| **Cap (self-hosted)**    | Self-hosted CAPTCHA solution       |

### Configuration

```yaml
security:
  captcha:
    enabled: true
    provider: turnstile # hcaptcha, recaptcha_v3, turnstile, cap
    site_key: your-site-key
    secret_key: your-secret-key
```

### Usage

CAPTCHA is automatically verified during:

- User signup
- User login (when adaptive trust determines it's needed)
- Password reset requests
- Magic link requests

For more details, see [Security Best Practices](/security/best-practices/).

## User Impersonation

Administrators can impersonate other users for debugging and support purposes.

### Enable Impersonation

Impersonation is gated by role, not a config toggle — no `impersonation_enabled` setting exists. The `POST /api/v1/auth/impersonate*` routes require the `admin`, `instance_admin`, or `tenant_admin` role.

### Usage (Admin Dashboard)

```typescript
const { data, error } = await client.admin.impersonation.impersonateUser({
  target_user_id: "target-user-id",
  reason: "Customer support",
});
if (error) throw error;

await client.admin.impersonation.stop();
```

### Security Notes

⚠️ **Impersonation is a powerful feature - use with caution:**

- All impersonation actions are logged
- Requires `admin`, `instance_admin`, or `tenant_admin` role
- Three modes: user, anonymous, and service impersonation (see [User Impersonation](/guides/admin/user-impersonation/))

## Next Steps

- [Row-Level Security](/guides/row-level-security) - Secure data with RLS policies
- [OAuth Providers](/guides/oauth-providers) - Configure social login
- [SAML SSO](/guides/saml-sso/) - Configure enterprise SSO
- [Security Best Practices](/security/best-practices/) - Security hardening guide
