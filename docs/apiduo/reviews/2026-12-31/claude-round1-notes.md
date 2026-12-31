I'm starting by reading AGENTS.md, since the project CLAUDE.md requires it, and then I'll go through the review documents. This is a read-only review, so I'm not going to change anything.



---

I'm going to check the claims against the actual source code myself, starting with the access token routes, the auth middleware, the scope test, and the announcement routes.



---

I'm going to read the auth middleware first, lines 1 through 420, then the access token routes at the top and the 480 to 540 section, and finally the scope test file in the router.



---

I'm checking where the access-token session rule actually gets enforced. It only runs through the auth helper when access tokens are in use and through the user-auth fallback for PATs, so an anonymous route with no auth middleware never hits it and wouldn't return a 401 from that rule. The declaration is just a table entry, and enforcement happens only inside the middleware.

I'm checking whether the anonymous OAuth route, which is declared with the session rule, would ever hit that rule, since it only gets enforced through TryUserAuth for PATs and that would just fall through to anonymous. The docs say anonymous endpoints should use the any rule instead, and with TryUserAuth that rule would let a PAT pass as an authenticated user, so the `sms/verify` bind scene looks like a risk if its handler reads the user id directly rather than the session identity.

I'm checking whether the OIDC userinfo route, which takes a Bearer access token, could be affected by any global middleware on the api router that parses the Authorization header, such as audit or rate-limit layers.

I'm now going through the doc's claims against the code: first whether the four API prefixes in CONVENTIONS.md match what the task lists, then whether the `/api/apiduo/admin/auth/*` paths it uses are real. I also want to flag that the WeChat start route is listed as GET in one section and POST in another, since a GET that sets a cookie could be started cross-site.

I'm now checking the roadmap against the v2 design: §12 still lists two upstream steps for `sms` and `LastLoginMethod`, which conflicts with the zero-change claim, and §5.1 S5 points to an §8 patch that §7.3 seems to rule out. I also need to confirm the `promo_eligibility` and `user_promo_entitlements` names, and reconcile the SSO cookie expiry wording, which mentions both idle and absolute 7-day limits.

I'm going to read through the listed source files directly rather than hand it off, since the review needs the exact code paths. I'll start with the auth flow and the session/security helpers, then check the docs and router setup.



---

I'm checking the route prefixes against the conventions, and the planned `/api/apiduo/auth/*`, `/api/apiduo/oidc/*`, and `/api/apiduo/admin/auth/*` paths all fall under the allowed `/api/apiduo/*` prefix. Next I'm looking at the setupLogin function in controller/user.go.

I'm now checking whether any global middleware on the `/api` group, like the CSRF origin guard or rate limits, would touch the anonymous endpoints. Since those endpoints skip the user-auth middleware, the access-token check never runs on them, so declaring them with an any-rule only serves the route-coverage test.

I'm tracing whether the OIDC userinfo endpoint, which takes a Bearer access token in the Authorization header, could be touched by a global middleware on the `/api` group. I'm also checking how `sms/verify`, which serves both anonymous login and session-bound binding, behaves when it runs under TryUserAuth with a session rule: a PAT would just be treated as anonymous rather than rejected. Next I want to read router/api-router.go to see what global middleware is registered.

I'm checking whether the OIDC userinfo route, which takes a Bearer access token, could be caught by a global audit middleware on the `/api` group that looks up Authorization headers. An opaque OIDC token might get mistaken for a legacy PAT, so I need to see what middleware is registered. I'll read the top of router/api-router.go and router/apiduo_routes.go next.



---

I've found that enforceAccessTokenRoute is only called from authHelper when useAccessToken is set, and from TryUserAuth when a PAT is used. That means anonymous routes with no auth middleware never reach it, so a route declared accessTokenSessionRule wouldn't actually block unauthenticated requests. The same goes for accessTokenAnyRule: without auth middleware it's never evaluated.

I'm checking whether the AccessTokenAudit middleware, registered on apiRouter, changes anything for anonymous routes. There's also a concern about a route that's anonymous-or-session using TryUserAuth with accessTokenAnyRule: a scoped PAT could be accepted as identity for the sms/verify bind scene, which would let it bind a phone number. I want to confirm that before drawing a conclusion.

I'm checking the wechat/start route next. The spec says POST in one place and GET in another, and a GET that sets a cookie and creates a flow would be exposed to CSRF, though the main risk I see is that the single `wx_flow` cookie gets overwritten when the user opens a second tab, which breaks the first tab's login.

I'm looking at the WeChat QR login flow next, where the risk is QR phishing: an attacker starts a login in their own browser, shows the QR to a victim, and if the victim scans and confirms, the code ends up in the attacker's browser and they log in as the victim. Cookie binding wouldn't stop that, since it's inherent to how WeChat QR login works.

I'm now weighing the WeChat callback step: it reads the flow with GetAuthFlow, exchanges the code, and only then marks consumed_at, which is non-atomic and lets two concurrent callbacks both get through. The WeChat code is single-use, so the second exchange should fail, making this low severity. I'd rather consume the flow atomically first and then exchange, though that means a failed exchange burns the flow, which is a trade-off I still need to weigh.

I'm now checking the cross-database case: the start flow is written to the originating site's own DB, yet the callback lands on passport, which may not be able to see that flow at all. Since the docs say this login works across all sites, that mismatch needs confirming.

The spec's cross-database section says those sites must go through the Passport OIDC flow, so calling S3 "available to all sites" is misleading. Following it literally would break login on any site with its own database. I'll flag this as a likely doc bug, a P1 if implemented as written. I still need to check whether tokenduo.cn and jieapi.cn are served by multiple instances sharing one database.

Next I'm checking how setupLogin decides the login method and what StartLoginVerification does for a passwordless account, since the SMS login path depends on that. After that I'll look at the step-up grant against the upstream security_proof requirements on sensitive endpoints like password change, PAT creation, 2FA, passkeys, and account deletion.

Next I'm reading service/security_verification.go to see what verification methods upstream offers accounts with no password, 2FA, or passkey. If a pure-phone user gets no method, upstream either blocks them from creating PATs, enabling 2FA, or registering a passkey, or lets the request through unverified, which would be a bypass. I'll also check whether the first password set skips verification, since an SMS session could then take over the account.

I'm now checking how the upstream security verification applies to accounts with no password, 2FA, or passkey. If a phone-only account is allowed to set a first password or change sensitive settings without any proof, an SMS login session could take over the account. Even plain SMS login would expose API keys and the wallet balance, so the recycled-number defenses only protect password reset and rebinding, not the session itself.

I'm considering the mitigation for recycled-number takeover: accounts inactive for a long stretch could require a second factor or re-verification before an SMS login is accepted. Accounts with 2FA already get a challenge, so the gap is accounts without it, where SMS is the only factor. One option I'm weighing is a phone-status check like Alibaba Cloud's 二次号检测 API to flag numbers that may have been reassigned.

I'm weighing the cross-database account-claim step: the claim asks for account A's password or a fresh SMS code on this site, but the phone_number_verified flag was set at Passport at some earlier point, possibly years ago. If that number has since been recycled, the SMS check here adds no real assurance beyond what Passport already recorded, so I need to check how stale that verification can be.

I'm noticing that on day one the cross-database site won't have any phone identities in its own table, so every Passport user would get a fresh local account even if they already have an old password account there. The doc's fallback, linking the account to the unified Passport login after logging in, only kicks in once SSO has already created the duplicate.

Now I'm seeing a state-machine gap: if the user first taps one-click phone login, a new local account gets created and its sub is locked to it, so relinking the old password account (id=500) later would collide on the unique issuer/subject pair. Nothing in the spec says how that gets moved or merged, which makes it another P1 to flag. I'm also checking whether the cross-database site has its own phone identity table and SMS capability for the claim step.

Next I'm checking the OIDC provider's handling of the authorize endpoint: silent code issuance to registered clients without consent is fine for first-party apps, but `prompt=none`, `max_age`, and `auth_time` are unspecified. I also need to confirm that the SSO cookie is sent on top-level navigation under SameSite=Lax. The last thing to examine is session fixation at the central login, since the passport login page performs SMS verification on its own host and then creates a session row and reference.

Next I'm checking the OIDC flow's return path: after login on the passport host, the original authorize parameters have to survive the trip back, and if they ride along in a URL the return target needs validating to rule out an open redirect. I also need to confirm that a 2FA-enabled account doesn't get an SSO session until the second factor is complete.

I'm checking how the SSO session gets created on the passport host. The authorize request is a top-level navigation, so the upstream access token isn't sent, and the refresh cookie is scoped to a different path and won't be sent either, which means the authorize endpoint has no clear way to recognize an already logged-in browser.

I'm checking how the SSO session would get created, since the authorize request is a top-level navigation with no upstream token or refresh cookie attached. That means an XHR endpoint would have to set the session after login, and the 2FA path has no point where that happens safely, so the spec leaves a gap there.

I'm looking at the 2FA case: if the SSO cookie were set in the SMS verify handler before the second factor is checked, a user with 2FA could get an SSO session and the cross-database site would log them in, since that site may not enforce 2FA itself. I'm flagging that as a P1 gap the spec doesn't address, and it needs to be reflected in the AMR mapping too.

I'm now looking at how the OIDC client secret is stored, since it seems to live in the options table and could be exposed through the option endpoint. I also want to check whether there's any table defined for access tokens, grants, or clients on the provider side.

I'm checking how the option listing filters secrets, since the OIDC client secret may sit inside a JSON blob in the options table that would be returned whole. I also want to confirm how the consumed auth flow row can be read back to get its grant_id, because the consume call returns nothing on replay.

I'm checking the token endpoint's ordering: the replay revocation comes before client authentication, so I need to confirm client auth happens first and that the PKCE verification is done atomically with consumption.

I'm checking the RS256 key handling next: a PEM in a multi-line env var is awkward, and rotation would need a `kid` with overlapping JWKS, which the doc mentions but never designs. Multi-instance deployments would also have to share that key.

I'm checking the discovery URL in the doc: for an issuer with a path, OIDC Discovery puts the config at issuer plus `/.well-known/openid-configuration`, not the RFC 8414 style with the well-known segment inserted before the path. So the doc's §4.2 address looks wrong and should be flagged.

I'm checking the discovery URL in §4.2 against the OIDC and RFC 8414 rules, and they seem to be swapped. The standard OIDC location is the issuer with `/.well-known/openid-configuration` appended, which the doc already uses in its discovery endpoint, so the implementation is fine. The alternate address it gives is the RFC 8414 form, which places the well-known segment before the path instead.

I'm checking the discovery URL against the OIDC Discovery spec, which puts the configuration at the issuer with `/.well-known/openid-configuration` appended, so the implementation is correct and only the doc's alternate address is wrong. I'm also looking at whether the CONVENTIONS quote in the doc matches the file's path prefixes.

I'm checking whether the step-up credential verify endpoint goes through the same failure counters and lockout as the regular login path, since a password or TOTP check that skips them would open a brute-force route around upstream protection. I also want to confirm that the step-up grant looks up its user and session from the flow row's columns rather than trusting the payload.

I'm checking how the 2FA step-up verification is protected, since the credential verify endpoint might call the password and TOTP checks directly and skip the upstream lockout counters and TOTP replay tracking. I also want to see whether the step-up flow can reuse the existing proof-token scope that email binding already uses.

I'm weighing whether the step-up flow should reuse the upstream proof with the existing `account.binding.bind` scope for password, 2FA, or passkey users, which would need no upstream changes, and keep a self-issued grant only for pure-phone SMS users. The v2 version of the spec went the other way and made a self-issued grant cover everything, which would duplicate credential checks, so I need to see what upstream verification already provides. I also see that `password.reset_by_sms` is listed as a step-up action requiring a login session, even though password reset is an anonymous flow, which looks like a contradiction in §7.2.

I'm checking whether the forgot-password route can really work: it's anonymous, yet the action calls for a session, and non-first-time password changes require the original password. I need to see how the anonymous flow gets past the session check.

I'm checking how the anonymous SMS password reset would actually call into the model layer, since `ChangeUserPassword` requires a session and the original password, which a forgotten-password user can't provide. That means the doc's S6 flow needs its own transaction for hashing, bumping the auth version, updating the password, and revoking sessions, and the spec doesn't say which function it uses.

I'm looking at the pre-registration cool-down next: the 24-hour window for a newly rebound phone to be used for password recovery doesn't actually protect much, since an attacker who rebinds can simply log in by SMS on the new number and use the account directly. Rebinding itself needs a verified code from the old phone, so that's the real gate to check.

The recycled-number attacker gets a full takeover of any account without 2FA or a passkey: SMS login, then a step-up on that same number, then rebinding the phone and setting a password. The 24-hour rule only covers a newly bound phone, not a long-dormant one, so it does nothing here. The doc's §5.2 claim to defend against number recycling doesn't hold for that majority of accounts, and the only real mitigation I can see is some kind of dormancy check.

I'm looking at the dormant-account case now: a recycled number tied to an older account needs extra proof before anyone can reach it, such as a password, a bound WeChat scan, or a carrier check. The doc's 2FA-style backup only sits at P2, but for dormant accounts with assets it belongs at P1, since the current defense is mostly a name without substance. I'm also noting that a new registration on a recycled number can land directly in the previous owner's account, exposing their keys, logs, and balance, which is a privacy issue even when nobody is attacking.

I'm noticing that the roadmap still lists upstream changes (2 blocks for the `sms` step-up method, 1 for `LastLoginMethod`), which conflicts with the v2 claim of zero upstream changes. That stale line in §12 P1 is a clear internal contradiction, and the §5.1 S5 note about the old `UnbindUserOAuthForSession` check also seems to point at upstream work.

I'm checking whether upstream's unbind path counts the new phone and WeChat identities when deciding if a user still has a login method. If it doesn't, it will over-block, which is the safe direction. The reverse case worries me more: other paths that remove login methods, like deleting a passkey or unbinding a built-in provider, may leave a phone-only account stranded, and upstream doesn't know phone counts as a login method at all.

I'm checking whether upstream login handles a pure-phone account with an empty password, since an empty-hash comparison could let a login through if input validation doesn't reject it. I also want to see how OAuth-created users are stored, since they may share that empty-password state.

I'm checking the user model's validation path and whether the AffCode generation retries on collision, plus confirming that the helper functions the doc relies on (FinishInsert, PublishUserAuthCache, IncrementUserAuthVersionWithTx, and the rest) actually exist. I also want to verify the birthday-collision estimate for a 4-character code over 62 characters.

Checking whether a 4-character code over 62 symbols gives a real collision risk at this scale; the per-registration rate looks small, so the worry is mostly about how the review framed it. Next I need to confirm whether upstream Insert retries on a duplicate AffCode and whether existing rows already carry one.

Checking whether `Insert` already handles the AffCode collision with a retry, since wrapping `InsertWithTx` in a few retries would handle the roughly 0.07% per-registration failure rate without duplicating user-creation logic.

I'm checking how the unique-key conflict plays out inside the transaction: on PostgreSQL a failed insert aborts the whole transaction, so the suffix-retry has to happen at the outer level rather than inside it. I'm also looking at whether locking the target phone identity row with FOR UPDATE actually prevents a race when that row doesn't exist yet.

Now I'm checking how upstream's `lockNormalizedEmail` handles email locks, since the doc's `FOR UPDATE` on a missing identity row looks like it could deadlock on MySQL's gap locks.

I'm now checking the SMS verification step, where the plan seems to hold a local flow row lock while calling the external SMS check. That's a concern, since an outbound HTTP call inside an open transaction can stall other requests and, on SQLite, block all writes.

I'm now looking at the SMS verification step, where the plan seems to hold a local flow row lock while calling the external check. An outbound call inside an open transaction can stall other requests, and on SQLite it could block all writes. On MySQL, a flood of these flows could exhaust the connection pool, so I'd rather commit the attempt counter first and verify outside the transaction.

I'm considering whether the scene-binding on the SMS code is enough to stop a code sent for one flow from being reused in another, and I'm working through a phishing relay scenario where the victim reads out a code and the attacker tries to pair it with a flow they started for the same phone.

I'm looking at the PNVS verification flow, where the code is checked against the cloud service using only phone, code, and scheme, so the local flow binding has to carry the scene restriction. I'm working through whether a code sent for one flow could be accepted on another flow that is still pending for the same phone, focusing on what happens when the user submits a code from an older send.

I'm working through whether a code issued for one flow could validate another pending flow for the same phone, since the cloud check only looks at phone, code, and scheme. A hijacked session could start a step-up flow that sends an SMS to the victim, but the victim's later legitimate login would replace that code, so the attacker can't reuse it. The remaining risk is phishing, where the victim is tricked into relaying a code.

I'm considering what happens when Redis is unavailable, since the SMS rate limits on L2, L3, and L6 all depend on it. The doc doesn't say whether SMS sending should fail closed in that case, and I'd want to check how the repo behaves when Redis is disabled.

I'm now checking how the repo's rate limiting behaves when Redis returns errors, since the SMS limits on L2, L3 and L6 depend on it. Then I'll look at the anti-enumeration claim on `sms/send`: both existing and new numbers get an SMS under auto-register, so enumeration only matters when auto-register or registration is turned off.

I'm weighing whether to treat the captcha T002 case as a fail-closed rule for SMS sending only, with a tighter global rate, rather than building a local proof-of-work challenge, since that would be heavy for a P1 fix. I can't confirm the Aliyun specifics from the doc alone, so that part stays unverified.

I'm going to see whether a web search tool is available to check the Aliyun SMS specifics, since I can't confirm the T001/T002 codes or the QPS limits from the doc alone. On the code side, I'm looking at how the `init()` route registration works: it's a map write, so the existing tests would catch any route under `/api/` that's declared twice or left out entirely. For anonymous endpoints, the declared rule type only matters on the PAT path, so a route with no auth middleware never gets a 401 or 403 either way.

I'm checking the audit middleware to confirm it doesn't enforce anything on its own. The precedent routes that pair `accessTokenSessionRule` with `TryUserAuth` treat a PAT request as anonymous rather than aborting, which seems like the right fit for anonymous login endpoints. That makes `accessTokenAnyRule` on `sms/verify` look like the wrong choice, since it would let a PAT of any scope authenticate as the user.

The concern about 401/403 on truly anonymous routes doesn't hold, since without auth middleware the rule type never gets enforced. The real risk runs the other way: `accessTokenAnyRule` on `sms/verify` would let a narrow-scope PAT bind an attacker's phone and then log in as the user. I'd declare the auth endpoints with `accessTokenSessionRule` instead, as the existing OAuth routes do.

I'm checking how the global audit middleware treats an unknown Bearer token on the `/api` group, since the OIDC userinfo endpoint sends an opaque access token in that header. If it does a legacy lookup against the users table on every call, that's wasteful but not a security issue.

I'm checking whether the global audit middleware does anything to an unknown Bearer token on the `/api` group, since the OIDC token endpoint will see opaque tokens there. I'm also looking at `GlobalAPIRateLimit`: if the backend-to-backend calls for token and userinfo all come from one relying-party IP, a per-IP limit could throttle every login on the other site, so I need its defaults.

I'm checking the global rate limiter values next, since the OIDC token and userinfo calls from one relying-party server could all come from a single IP and get throttled by a per-IP cap. I also want to see whether the stricter critical limiter is applied to passport endpoints, and how the server determines client IPs behind proxies.

I'm checking whether the `session.site_id` claim in §2.1.3 can actually work, since `user_sessions` has no such column and the table is upstream, so it can't be changed. Access tokens are bearer tokens held in JS memory and only host-bound by the browser, so a token from tokenduo.cn would still work on jieapi.cn for the same account. That isn't an escalation, but the coding-versus-full surface restriction could be bypassed, which is already an existing property, so I'll either drop the claim or flag it as a P2 note.

I'm now checking the WeChat login flow for cross-site issues: the `wx_ticket` return path and the `wx_flow` cookie look safe against login CSRF, since a ticket only works alongside the matching browser cookie. The remaining worry is the pre-binding case, where an attacker scans with their own WeChat to get a bind ticket and then tries to attach a victim's phone number to it.

I'm thinking about the bind-phone flow as an attack path: an attacker who phishes one SMS code could attach their WeChat to the victim's account and keep scan-login access. Pure-phone accounts have no email to notify, so the in-site notice alone isn't enough, and I'm weighing an SMS alert on WeChat binding plus a 2FA check where it's enabled.

I'm checking whether the `wechat/start` handler trusts the request Host header: if the host isn't in the brand registry and the fallback derives the origin from Host, a spoofed header could send the callback and its `wx_ticket` to an attacker's domain.

I'm checking the WeChat start handler's host handling: a forged Host header would only give an attacker a cookie in their own browser, and nginx's server_name already limits which hosts reach the app. Still, I want the handler to reject any host that isn't in the brand registry rather than deriving an origin from it.

I'm considering a fix for the WeChat flow's cookie overwrite: if a user opens two tabs, the second start replaces the first flow's cookie, so a legitimate scan in the first tab fails with a 403. Reusing the existing browser-binding cookie value instead of overwriting it looks like the simplest way to avoid that.

I'm seeing a likely bug in the callback: the flow returns to the public origin, which is the apex domain, so a user who started on www would have their cookie sent to a different host and the login would fail every time unless nginx redirects www to the apex. The fix is to return to the validated origin host that started the flow, or to enforce a canonical redirect.

I'm now looking at the OIDC client callback: it's a top-level cross-site navigation from passport, so the Lax cookie does get sent there, which is fine. The open question is whether the callback then calling setupLogin and returning JSON still lets the frontend handle the 2FA step correctly.

I'm now checking the OIDC client callback in §9.2. It's a top-level navigation into a backend API URL that returns JSON, so the user would land on a raw JSON page with the access token in the body, and nothing on the frontend would handle the 2FA step. That's the same problem I flagged for WeChat, and it would block the P2 implementation as written.

I'm weighing whether to label the OIDC callback as P0 since it breaks as written, but it only blocks the P2 stage and the fix is small, so I'm leaning toward P1 and still deciding how to present that choice.

I'm checking the OIDC client callback for whether setting the refresh cookie on a cross-site top-level navigation response works, and it does, since Strict cookies can be set there even though they aren't sent. I'll also verify in the code that setupLogin writes the cookie and returns JSON, and that the id_token comes back over TLS from the token endpoint, where signature validation is optional.

I'm checking the migration: the struct sets Subject to varchar(190) while the prose says varchar(128), and RevokedAt appears in the struct even though the prose says to drop it. I'm also working out whether the composite index fits within MySQL's key length limit under different row formats.

I'm checking whether the migration's index fits MySQL's key length limit: the struct uses varchar(190) for Subject while the prose says 128, and the index could exceed 767 bytes on older row formats, so I want to confirm the row format on the production databases.

I'm checking the migration's index sizing: shrinking the provider, app_id and subject columns to 16, 32 and 64 characters would keep the composite key under MySQL's 767-byte limit, which is a safe choice. Next I'm looking at the SSO session table, where the session id and token hash are both unique, so one of them is redundant, and I still need to decide who cleans up expired sessions.

I'm weighing whether the phone-number pepper should be a dedicated stable secret like `APIDUO_PHONE_PEPPER`, since tying it to SessionSecret would wipe all entitlements on rotation. Then I'm checking whether the AutoMigrate on restart could repeatedly alter existing tables, starting with model/main.go.

I'm checking whether the coding-plan block sits inside migrateDB or whether a migrateDBFast path could skip creating these tables. I also want to confirm the claim about the early return at line 215, and I'll quickly glance at the invite binding without digging deep.

Next I'm going to check the ASVS IDs I cited against the CSV, then look at how the upstream sensitive endpoints handle verification, especially what a phone-only user with no password, 2FA, or passkey can actually reach.



---

I'm reading through more of the source to get a grip on the codebase. I plan to check the relevant ranges in controller/user.go and the Insert function in model/user.go.



---

I want to see what triggers the second-factor requirement for a "mobile_sms" login, so I'm going to read the service login verification code, starting with StartLoginVerification.



---

I've noticed that `common.SessionCookieDomain` is set in `WriteRefreshCookie`, even though the doc says cookies should be host-only with no Domain. I need to check what value the environment actually sets for it. I also want to look at the security verification policy around lines 356-410, and at how StartLoginVerification restricts VerificationScopeLogin to the 2FA and passkey methods.

I'm checking whether login 2FA applies only when the user has 2FA or a passkey enrolled, and then I'll read the security verification code in the two line ranges.



---

I'm noting that the login challenge flow isn't bound to the browser, since it's created with just the user ID, so the challenge token returned in the JSON response is fine for the POST caller that already passed the wx_flow cookie check. Next I'm checking the security verification policy for the login scope and what methods it allows for 2FA users.

I'm confirming that the 2FA login check passes for the SMS path, since the server requires a second factor. Next I'm looking at whether declaring the session rule on an anonymous endpoint would cause enforceAccessTokenRoute to block requests before they reach the handler. From what I can see, that function only runs through the auth middleware, so an anonymous route without it never hits that check and the declaration is harmless.

The anonymous endpoint question looks settled: declaring the session rule here is harmless, since enforceAccessTokenRoute never runs without auth middleware. The open concern is `sms/verify`, which is anonymous-or-session and uses TryUserAuth with an Any rule, so a PAT request could reach the handler with an id set. Checking GetSessionAuthIdentity, PAT requests carry an empty SessionID and get rejected, so the handler is safe if it uses that helper. Still, declaring the session rule across the board would be the cleaner design.

I'm checking whether the access token audit middleware or the global rate limiter does anything with the declared rule, and I'm also confirming the declared-route check only applies to registered panel routes.

I'm checking the task prompt's path prefixes against CONVENTIONS.md, which lists `/api/agent/*`, `/api/apiduo/*`, `/mcp`, and `/v1/apiduo/*`. The prompt's version differs, so I'll flag that mismatch; the doc's `/api/apiduo/admin/auth/*` routes still fall under `/api/apiduo/*`.

Next I'm running the markercheck tool in read-only mode to see whether it writes anything. Then I'm going through the model migration block, the passkey unique index, and the OAuth code path, including the frontend provider. The WeChat flow has a contradiction around consuming the original row versus marking it consumed, and I'm checking whether two concurrent callbacks with the same state could race.

Now I'm looking at the WeChat callback's ordering: it reads the auth flow without consuming it, exchanges the code, and only then writes the ticket, so the state should be consumed atomically before the exchange. The bigger concern is browser binding: the `wx_flow` cookie is host-only on the initiating domain, so it won't be sent to the passport callback host, which means the callback can't verify the browser that started the flow.

I'm now working through the reverse case, where an attacker starts the WeChat flow and sends the victim the QR link carrying the attacker's state. The victim's ticket would land in the victim's browser, where the attacker's cookie is absent, so that path fails; I'm checking whether any other route lets the attacker obtain the ticket.

I'm weighing QRLjacking as the residual risk: an attacker shows the QR in their own browser and a victim who scans and confirms hands them the ticket. Cookie binding can't stop that, and the WeChat confirmation screen is the main defense, which matters since every brand here shows the same app name.

I'm now looking at the bind-phone branch, where a WeChat login with no existing binding leads to proving a phone number by SMS and then attaching the WeChat identity to any account already tied to that number. Since SMS alone can already log into that account, the WeChat binding effectively adds a permanent credential on SMS proof alone, which means a recycled number could let a new owner take over the account.

I'm now considering the account-merge case: a recycled number that logs in over SMS lands in the old owner's account, which holds balance and API keys. So the 二次放号 defense doesn't really hold on the daily login path. A possible fix is an inactivity check that requires extra verification when the phone hasn't been confirmed for a long stretch, such as 90 days or more.

I'm looking at the dormancy gap: the doc's `VerifiedAt` only records when the phone was first bound or last rebound, and nothing uses it to detect a long-idle number on login. So a recycled number can log straight into the old owner's account over SMS, and the 24-hour cool-off doesn't help because that number was bound long ago.

I'm checking whether the phone-only chain can reach full takeover: SMS login, then WeChat binding, then password reset, since the allowlist permits SMS step-up for those actions on accounts without MFA. The doc claims a defense here, but nothing in the mechanism covers recycled numbers, so I'm treating it as a P1 gap and considering a dormancy gate. I'm also about to check how upstream token generation chooses its proof methods for a phone-only user with no password, 2FA, or OAuth.

I'm seeing that upstream's proof-method logic leaves pure-phone users with only an unavailable OAuth option, so they can't set up 2FA, register a passkey, create a PAT, or delete their account until they first set a password through the local `password.set_first` route. That means the §7.2 flow is a real prerequisite the doc doesn't call out as a dead-end.

I'm checking whether creating API tokens requires a security proof at all, and I'll look through the controller's RequireSecurityProof usages. For a user with 2FA, SMS login stops at the 2FA challenge, so they're protected there. For a password-only user without 2FA, SMS login followed by an SMS password reset leads to full account control, which is the SMS root-of-trust gap I'm weighing.

I'm noting that the hard-coded SMS prohibition on generating PATs and deleting accounts is easy to get around for non-MFA accounts: SMS gets a password reset, and the new password then passes the proof check. That makes the list mostly cosmetic for those users, so I'm flagging it as a P2 honesty issue tied to the recycled-number problem. I'm also about to check how existing password accounts, which have no phone bound yet, fit into phone login.

I'm checking the bind-phone path for existing accounts: a number already tied to an account leads to a confirmation step, and I want to see whether the WeChat callback's ticket issuance matches what the doc's table says about one-time tickets and their lifetimes.

I'm checking the wechat/start method: the spec says POST in one place and GET in another, and since the PAT rule keys on method plus path, that mismatch matters for the test. I'm also looking at the SameSite=Lax setting on wx_flow, since the passport's redirect back to the sign-in page is a top-level GET that should still carry the cookie.

I'm checking the cross-site cookie behavior: the passport domain is same-site with the main site, so the SPA's same-origin POST to `/wechat/complete` carries the cookie, and Lax still sends it on the top-level redirect back. I'm also noting a possible gap in the QR flow when multiple tabs are open, which I still need to check.

I'm looking at the multi-tab case: a second `wx_flow` cookie overwrites the first, so the earlier tab's flow fails the hash check. I'm considering per-flow cookie names or reusing an existing device nonce, and I'm also weighing a `__Host-` prefix on `wx_flow` to block sibling-subdomain cookie tossing.

I'm looking at whether the `wx_flow` cookie name is safe from cookie tossing: a sibling subdomain under attacker XSS could set a cookie on `.tokenduo.cn` and overwrite the victim's binding value, enabling a login CSRF onto the attacker's account. Since the doc requires `__Host-` or host-only cookies but the binding cookie doesn't follow that, I'm flagging it as P1.

I'm checking the cookie name on `wx_flow` against the doc's `__Host-` requirement, since a sibling subdomain could overwrite it and set up a login CSRF. I'm also considering whether the SMS login path has a similar CSRF gap.

I'm checking the SMS verify endpoint for login CSRF: a cross-site form POST can't send a JSON content type, but the Login handler decodes the body regardless of content type, so the JSON and Origin enforcement the doc describes has to actually be in place.

I'm checking the OIDC authorize endpoint: an existing SSO session gets a 60-second code and a redirect straight back to the client, and I'm noting that `prompt` and `max_age` aren't specified, plus how `nonce` is stored and carried into the id_token. Next I'm considering whether a login CSRF could push a victim's browser into an attacker's SSO session on the passport domain.

I'm checking the OIDC hub next: if an attacker could plant an SSO session at passport in the victim's browser, every relying party's authorize call would silently sign them into the attacker's account, and RP-side state binding wouldn't stop that. So the hub's login endpoints have to be CSRF-safe, and I'm confirming the cookie binding covers that.

I'm noticing that the OIDC endpoints are mounted on every host the app serves, so tokenduo.cn and jieapi.cn expose `/api/apiduo/oidc/authorize` and `/token` too, not just passport. Since the `__Host-apiduo_sso` cookie is host-only to passport, a request to authorize on tokenduo.cn wouldn't see it, and it would fall through to the login page and could set a fresh SSO cookie on that host.

I'm noting that the OIDC endpoints are served on every host, so I'll need Host-gating so only the passport host exposes them, with a role flag to switch that on. I'm also checking that the passport host doesn't end up serving the full dashboard and relay surface by default, since an unknown host falls back to the full surface setting.

I'm checking the passport host: it would also serve the full dashboard and relay surface unless it gets its own restricted surface. Next I'm looking at the cross-library phone claim, where the RP asks for a password or a fresh SMS code right after the hub already verified the number, and wondering whether that repeat step is really needed.

I'm considering the phone-claim step: re-verifying by SMS is only redundant if the hub session proves a recent phone check, so it stays unless `amr` shows sms with a recent `auth_time`. I'm also thinking about the takeover risk where a recycled number at the hub would hand over every linked RP account, since `sub` is bound permanently.

I'm checking whether the OIDC code replay handling can revoke the right grant: when a code is reused, the flow row is already consumed but still readable, so I'm looking at how to find its grant_id from there.

I'm checking the code replay path: once a code is consumed, the flow row is still readable, so I can look up its grant_id and revoke it. I'm also weighing whether a failed PKCE or client check should burn the code, since a consumed-then-rolled-back attempt leaves it usable, though the 256-bit verifier makes brute forcing it impractical.

I'm checking where OIDC client secrets and tokens would be stored, since the doc defines tables for identities, SSO sessions and entitlements but none for clients, grants or access tokens. I'm weighing whether the client registry lives in brand site options and whether the hub holds only hashed secrets or the raw values from the server env file.

I'm weighing whether to drop access tokens and userinfo altogether, since putting the phone and auth-method claims straight into the id_token would make the grant-revocation logic moot, and a minimal id_token-only OP is easier to get right at P2.

I'm working out how to rotate the RS256 signing key without breaking validation, since the private key lives in each replica's .env and a rolling restart could leave replicas publishing different key sets. The plan I'm weighing is a two-phase rotation: publish the new public key in JWKS first, and only switch signing to it once every replica serves both keys.

I'm looking at the skin parameters on the Passport login page, where brand name, logo and accent color get rendered through a whitelist, and checking whether that input needs sanitizing.

I'm looking at the skin parameters on the authorize URL: if brand name or logo came straight from the query string, an attacker could dress up a phishing page as an official one, so I'd tie them only to the client_id's registry entry. Then I'm noting that the 30-day local RP sessions don't end when the hub freezes an account, since `AuthVersion+1` can't reach other databases without a back-channel logout, which the first version doesn't have.

I'm weighing the cross-database problem: a password change, phone rebind, or ban at the hub doesn't reach RP local sessions, which can live up to 30 days and keep refreshing. I'm considering either back-channel logout from the hub or periodic re-checks from the RP, with an `auth_version` claim stored per link as the simpler option.

I'm flagging the SSO session design as P1 since it only matters for the cross-database stage. Same-database sites just have each brand log users in separately by SMS, so the SSO cookie is only needed for the OIDC authorize flow. That means the P1 migration doesn't need `user_sso_sessions` at all, and I can trim it. I'm also checking whether a session fixation risk exists when an existing SSO row gets reused for a browser.

I'm checking whether reusing an existing SSO row for a different user on the same browser is safe, since that would let the new login inherit user A's session. I'm thinking the row should be rotated with a new secret on every authentication, which matches the ASVS session-token regeneration requirement, so I'm going to look at the ASVS 7 entries to confirm the exact wording.

I'm checking the SSO session expiry, since the doc gives three different lifetimes: an absolute 7-day expiry, a 7-day idle Max-Age, and a 2-day rolling idle window. I also need to work out whether a row created before 2FA completes could ever be treated as a full login, since the success path lives in `writeLoginResponse`, which the 2FA handlers reach separately.

I'm realizing the SSO cookie can't be written from inside the 2FA completion path, since that handler belongs to upstream code I can't hook. So the SSO session would have to be minted by a separate endpoint the hub's logged-in page calls once the local session exists.

I'm working out where the SSO cookie gets minted, since the authorize endpoint is a top-level navigation that can't read the in-memory Bearer token. The plan I'm weighing is a separate endpoint the hub's SPA calls after login completes, because the 2FA completion path belongs to upstream handlers I can't hook.

I'm seeing that if the SSO cookie gets set before setupLogin returns, a 2FA-pending user could end up with a session that lets an RP log them in without the second factor. So the SSO session has to be minted only through an explicit endpoint that runs after full login completes, and I'm flagging that as P1.

I'm checking whether the UserSession struct has a field recording the verification method, since `LoginMethod` only captures the primary login and the MFA fact is otherwise only in the audit log. Then I'm planning how the authorize request's parameters survive the login round trip, likely stored in `auth_flows` under an `oidc_authz_request` purpose.

I'm now checking the RP callback design, which says the backend GET endpoint calls `setupLogin(localUser, nil, c)` and returns JSON for the frontend to handle 2FA. That contradicts the earlier point that a hub-side 2FA must finish before any SSO session exists, so I need to reconcile which layer owns the challenge.

I'm seeing that the OIDC callback in §9.2 calls `setupLogin` from a top-level browser GET, so the user would be shown raw JSON with the access token and no frontend would handle the 2FA step. That's the same trap the review flagged for WeChat at P1-6, and this design has regressed into it.

I'm seeing that the callback's fix would follow the WeChat pattern: validate state and the cookie, then hand the result to the SPA through a one-time ticket instead of returning JSON to a top-level navigation. Simply pointing redirect_uri at the frontend `/sign-in` route, with the SPA posting code and state back, is another option I'm weighing.

I'm checking the SameSite=Strict refresh cookie against the same-origin POST that would complete the login, and it should be fine since the cookie gets set on that response. I'm also confirming that `setupLogin` picks up the login method from the context, which is already set at line 113.

I'm checking whether `AuthVersion` gets a default value on new users, since `StartLoginVerification` needs it above zero, and whether the insert path sets it. I'm also looking at the phone auto-registration grant: a new user gets `QuotaForNewUser` once per phone, so rebinding doesn't trigger another grant, but deleting an account and re-registering the same phone could.

I'm checking whether deleting an account leaves the phone's identity row behind, since the upstream self-delete path doesn't touch the new table. If the identity still points at a soft-deleted user, that phone could be locked out permanently and unable to re-register, so I want to confirm what the delete code actually does.

I'm looking at whether deleting an account leaves the phone's identity row behind, since the upstream self-delete, admin delete, and hard-delete paths don't know about the new identity table. If the row still points at a soft-deleted user, that phone could be locked out, or could farm new-user gifts by deleting and re-registering, so the login path needs to handle an orphaned identity explicitly. I'm also noting that admin binding-clear and the upstream unbind logic don't account for the new identities at all.

Checking whether user-side unbind paths, like passkey deletion, leave a phone-only account stranded. Then I'm weighing whether self-deletion for a pure-phone user has any path, since no OAuth method exists to prove the deletion scope, which matters for account-deletion compliance.

I'm checking whether the step-up credential endpoint has to reuse the upstream `security-verification` rate-limit bucket, since otherwise a stolen session could brute-force the password or TOTP outside the existing lockout.

I'm checking whether the step-up credential endpoint is rate-limited under the same `security-verification` bucket as the upstream password and TOTP checks, since otherwise a stolen session gets a separate guessing budget. I'm also noting that if it accepts a plain password for a user who has 2FA, it would skip the TOTP the upstream policy requires, so the 2FA case needs to stay enforced.

I'm checking whether passkey step-up can be offered at all, since the endpoint I'm designing is plain request-response and passkeys need a challenge flow. The step-up policy should mirror the upstream rule: if the user has TOTP or a passkey, only those factors count, with SMS allowed only in the rebind case where the original phone still works.

I'm weighing whether passkey-only MFA users can be handled at all, since my step-up endpoint is plain request-response and passkeys need a challenge flow, which would leave them stuck or pushed onto a weaker method. A better route may be to reuse the upstream operation proof through `service.ConsumeOperationProof` under the existing `account.binding.bind` scope, so I'm checking the AccountBind context in `BindVerificationOperation` to see whether it accepts a mobile provider.

I'm working out whether the upstream `ConsumeOperationProof` path can handle the mobile case, since the binding context might reject a "mobile" provider. If it can, password, 2FA, and passkey users can go through the upstream proof, and only phone-only accounts need the SMS grant.

I'm noticing the design doc contradicts itself: one section says the step-up check accepts both the upstream proof and the new grant, while a later version says only the new grant is accepted. The roadmap and the "zero upstream changes" section also still list upstream patches that the latest version removed, which could mislead whoever implements it.

I'm going to run the markercheck script and look at the coding-plan block in model/main.go around line 215. I also want to confirm that the apiduo surface helper in package common can read the brand registry without importing model, since it needs a registry populated by the option loader instead.

I'm considering whether a root-level PAT with option:write could alter the brand registry stored in the option table, which would let someone redirect the WeChat ticket flow to an attacker-chosen origin. That needs root-level access already, so it's lower priority; I'd just note it as a P2 item and suggest writing the registry only through a dedicated admin endpoint with step-up. Next I want to check how `GenerateOAuthCode` and the frontend handle this, to settle the correction I'm weighing.

Wrapping up the check on the step-up design and its policy gaps.

