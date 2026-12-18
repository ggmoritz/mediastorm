# plex.tv, authentication and official clients

What happens between a Plex-compatible server, plex.tv and the official Plex apps, and what that means for the test tooling of a mediastorm Plex bridge.

- Source: read-only study of ether (github.com/braedonsaunders/ether) at commit `ddf83ae468`. All paths below are relative to its repository unless absolute.
- ether is GPL-3.0. This document describes behaviour in our own words. Do not copy code or test data from ether into mediastorm.
- No request was made to plex.tv and nothing was run. Statements about plex.tv are what ether's code, comments, tests and docs show.
- Evidence levels:
  - **[E]** evidenced in ether (code, test or docs).
  - **[I]** inference or general knowledge, not evidenced in ether. Verify in the lab before relying on it.

## 0. Short answers

| Question | Answer |
|---|---|
| Can the server side be developed and tested offline? | Yes. Every plex.tv call goes to a replaceable base URL; ether's own tests use an in-memory plex.tv. [E] |
| Can an official client be tested offline? | ether has no example of it. Plex Web in a controlled browser is plausible, Android is possible but uncertain, TV/console/iOS apps are not realistic. [I] |
| Is a claim needed for official apps? | In practice yes. Apps sign in at plex.tv, read the server list there and send a per-server token they got there. [E] |
| Is Plex Pass needed? | Not for LAN streaming. Remote streaming needs Plex Pass on the owner or Remote Watch Pass on the viewer. [E] |
| What blocks us without the user? | A Plex account and one interactive approval (or one fresh `plex.tv/claim` code). After that everything is automatic. [E] |

## 1. Claiming

Files: `internal/plextv/client.go`, `internal/plextv/account.go`, `internal/plextv/registrar.go`, `internal/plextv/pubsub.go`, `internal/config/config.go`.

### 1.1 Identities

Two identities are used towards plex.tv. [E]

| | Server identity | Setup-app identity |
|---|---|---|
| Used for | claim exchange, device publish, certificates, presence | PIN sign-in, reading the account |
| `X-Plex-Product` | `Plex Media Server` | own product name (`Ether`) |
| `X-Plex-Version` | PMS version, default `1.43.4.10903-e5521bd8c` | application version |
| `X-Plex-Client-Identifier` | the persistent machineIdentifier | a second, separately stored identifier |
| `X-Plex-Device-Name` | friendly name of the server | friendly name plus "setup" |
| `X-Plex-Device`, `X-Plex-Platform` | Linux, Windows, MacOSX or FreeBSD | Web |
| `X-Plex-Platform-Version` | CPU architecture | |
| `X-Plex-Provides` | `server` | not sent |

Also sent: `User-Agent: <product>/<version>`, `Accept`, and `X-Plex-Token` when a token exists.

The machineIdentifier is generated at first start and must never change. Two servers with the same one confuse the account. [E]

### 1.2 Getting the owner's account token

Option A, PIN sign-in (interactive, recommended): [E]

1. `POST https://plex.tv/api/v2/pins?strong=true`. Returns id, code and expiry (about 30 minutes).
2. The human opens `https://app.plex.tv/auth#?clientID=<id>&code=<code>&context[device][...]=...&forwardUrl=...` and approves.
3. Poll `GET https://plex.tv/api/v2/pins/{id}?code=<code>` about once a second with the **same** client identifier until `authToken` is filled. 404 means expired.

A PIN created without `strong` has a short code that can be typed at `plex.tv/link`.

Option B, claim code: [E]

- The human opens `https://plex.tv/claim` while signed in and copies the `claim-...` code.
- Paste it in the UI or pass it by environment (`ETHER_PLEX_CLAIM`).
- It expires after minutes, is used once, is not stored, and is read only while there is no owner (`docs/install.md`, `docs/hosting.md`).

Option B skips steps 1 and 2 of 1.3.

### 1.3 Claim exchange

1. `GET https://servers.plex.tv/api/v2/user?includeSubscriptions=1&includeProviders=1` with the account token (who is this).
2. `GET https://plex.tv/api/claim/token.json` with the account token. Returns a `claim-...` token.
3. `POST https://plex.tv/api/claim/exchange?token=<claim>` with the **server identity** headers. The XML answer contains an `authentication-token`: this is the **server token**.
4. `GET .../api/v2/user` with the server token, to check that the owner is the same account.

Notes: [E]

- The server token is not the account token. Account tokens get 403 (code 1080) on the server-only access-token list. ether removed its fallback to the account token for that reason (git `b873df83c7`).
- PMS account APIs live on `servers.plex.tv`, general ones on `plex.tv`.
- A claim or unclaim creates a new device record, so the certificate must be requested again.
- Claim operations are serialised.

### 1.4 What is stored

In the configuration: [E]

- server token, machineIdentifier, setup client identifier
- owner's Plex ID and user name
- claimed flag, and whether the claim came from the environment
- published version, public port/host, custom URLs, secure-connection mode

In the certificate directory: the plex.direct certificate, its private key and a small state file (last attempts, hash).

In the database: users and **SHA-256 hashes** of their access tokens, never plain tokens.

The owner's account token is used only during sign-in.

### 1.5 Publishing the server

Every publish cycle does this, in order (`registrar.go`): [E]

1. `PUT https://plex.tv/devices/{machineIdentifier}` with repeated `Connection[][uri]=...` and the flags `httpsEnabled`, `httpsRequired`, `dnsRebindingProtection`, `natLoopbackSupported`. This is what makes the server appear in clients.
2. `POST https://servers.plex.tv/servers.xml?auth_token=<server token>` with an XML body: name, port, LAN addresses, version, machineIdentifier, and one entry per library (key, type, title, uuid, language). Needed for the library-sharing UI. A missing port gives 422. A failure here is not fatal.
3. Only with remote access: `PUT https://servers.plex.tv/api/servers/{id}/connectivity?asyncIdentifier=<uuid>`. The result comes back over the event stream (ether waits 12 s).
4. `GET https://plex.tv/api/v2/resources?includeHttps=1&includeRelay=1&includeIPv6=1` to confirm that the server is listed.

Rules that are easy to get wrong: [E]

- Publish **plain `http://IP:port`** addresses in every mode. plex.tv itself adds the `https://...plex.direct` variants and the `local` flag. Publishing a plex.direct name makes the server appear as remote.
- Never publish CGNAT/Tailscale addresses (100.64.0.0/10). plex.tv then rejects the whole update.
- If a real PMS runs behind the same public IP, use a different public port even when remote access is off. plex.tv pairs port and source IP and can drop the other server (git `d8ccc8cbd3`, `docs/install.md`).

### 1.6 Frequency

| Action | Interval [E] |
|---|---|
| Event stream ("heartbeat") | one permanent connection |
| LAN/WAN address check | 30 s, publish at once on change |
| Unconditional publish | 1 h |
| User and access-token sync | 30 min, plus on event |
| Sync caused by an unknown token | at most every 15 s |
| Owner, subscription, features | 6 h |
| Reachability self-test | 1 h |
| Certificate check | weekly, or earlier when due |
| After a failed publish | back-off 1 to 32 min |
| After a rejected server token | repair attempt every 15 min |

The heartbeat is a server-sent-events connection (`pubsub.go`):

1. `GET https://plex.tv/services/pubsub/servers` returns hosts.
2. `GET https://<host>/sub/eventsource/<ownerPlexID>/<machineIdentifier>?X-Plex-Token=...` stays open. While it is open, plex.tv reports `presence=true`.
3. Events: connectivity result, refresh certificate, reset token, account changed, sharing changed, home changed.
4. Reconnect after 5 min of silence, back-off 5 s to 2 min.

The regional `*.plex.bz` hosts present a certificate for `pubsub.plex.tv`, so the TLS server name must be set accordingly.

### 1.7 Unclaim

1. Stop the loops, mark as unclaimed. [E]
2. `GET https://plex.tv/devices.xml`, find exactly one device with our identifier that provides `server`.
3. `DELETE https://plex.tv/devices/{id}.xml`.
4. Forget the token.

If step 3 fails, the user must remove the server under Authorized Devices. Otherwise a later claim by another account is refused with 401.

## 2. How a client finds the server and is authorised

Files: `internal/plextv/devices.go`, `friends.go`, `home.go`, `internal/auth/auth.go`, `internal/auth/delegation.go`, `internal/frontends/plex/middleware.go`, `routes.go`, `handlers_server.go`.

### 2.1 Discovery

1. The app signs in at plex.tv and gets an account token. [E for the result, I for app-internal details]
2. It calls `/api/v2/resources`. Each server entry holds name, product, version, machineIdentifier, owner data, `owned`, `home`, `presence`, `httpsRequired`, `publicAddressMatches`, a list of connections (protocol, address, port, uri, local, relay) and an **`accessToken` for this viewer on this server**. [E]
3. It probes the connections, probably with `GET /identity` or `/`, and picks one. [I]
4. It sends the per-server access token as `X-Plex-Token` (header or query) to the server. [E]

GDM is the LAN discovery (`internal/remote/gdm.go`): UDP 32410 and 32414, multicast 239.0.0.250 and broadcast, an `M-SEARCH` request and an HTTP-like answer with name, port, machineIdentifier and version. It only delivers an address. The client still needs an accepted token. [E]

### 2.2 How the server validates a token

Order in `internal/auth/auth.go`: [E]

| Step | Online? | Result |
|---|---|---|
| 1. Is it the server token? | offline | owner |
| 2. Is its hash in the synced access-token table? | offline | that user |
| 3. Unknown: synchronise the list (rate limited) and try again | plex.tv | that user |
| 4. Still unknown: `GET /api/v2/user` with that token. Accept the owner, a known member, or an account whose resources contain this server with the right owner | plex.tv | that user |
| plex.tv not reachable | | 503 |
| otherwise | | 401 |

Caching: positive 15 min, negative 2 min, an old positive answer stays usable up to 24 h while plex.tv is down. At most 16 validations run in parallel, with a 20 s timeout.

So after one sync, **normal operation is offline-capable**. Only new tokens need plex.tv.

The list comes from `GET https://servers.plex.tv/api/v2/server/access_tokens?auth_token=<server token>`: XML with one token per user, the user's ID, restriction profile, settings and allowed libraries. Names and avatars come from `/api/v2/server/users` and its `subscriptions` and `services` variants.

### 2.3 User types

| Type | Behaviour [E] |
|---|---|
| Owner | Server-side account ID is always `1`, not the plex.tv ID (`internal/frontends/plex/accounts.go`) |
| Shared friend | Invited on plex.tv (Manage Library Access), own access token, optional library restriction by section key. A pending invitation gives no access |
| Home member | Own access token. The app switches user itself at plex.tv: `GET /api/home/users`, then `POST /api/home/users/{id}/switch?pin=...` |
| Managed user | As home member, but `restricted` and without user name, so use the title |

A member who is missing from a successful sync loses access.

For mediastorm: one Plex user maps to one mediastorm profile. The mapping is our design decision; plex.tv only supplies the IDs.

### 2.4 What the owner token opens

Owner-only routes: accounts, devices, server preferences, scheduled tasks, updater, metadata edits, sharing. Other users are refused. [E]

The official apps show server settings only for the owner. [I]

### 2.5 Without a token

Only these are public: [E]

- `GET`/`HEAD /identity` (claimed flag, machineIdentifier, version)
- CORS preflight
- static `/:/resources/*` and signed avatars

`GET /` needs a token and reports the sign-in state (`myPlex`, `myPlexSigninState`, `myPlexSubscription`, `ownerFeatures`, and so on). `ownerFeatures` must be passed through from plex.tv; Remote Watch Pass depends on it.

Plex Web from `app.plex.tv` is cross-origin. The server must echo the origin and expose the `X-Plex-*` headers.

`GET /security/token` issues a short-lived token from the server itself, for cast receivers (48 h in ether, without owner rights).

### 2.6 Exception: LAN without sign-in

`internal/frontends/plex/lan_signin.go`, git `68b6f2a27a`. [E]

- It matches the PMS setting "allowed without auth" for networks. Off by default.
- The owner selects one non-owner viewer. Requests from the LAN **with no token at all** act as this viewer.
- An empty or wrong token still gives 401. Proxied requests are excluded.
- Its purpose is a Plex Web that is served by the server itself, not by `app.plex.tv`. ether ships no Plex Web.

## 3. TLS and plex.direct

Files: `internal/plextv/cert.go`, `certmanager.go`, `certverify.go`, `internal/remote/uri.go`, `internal/app/frontdoor.go`.

### 3.1 Obtaining the certificate

Needs a claimed server. The private key stays on the server. [E]

1. `GET https://servers.plex.tv/api/v2/devices/{machineIdentifier}/certificate/subject` with `Accept: application/xml` (otherwise 406). Returns the common name `*.<hash>.plex.direct` and the exact subject in binary form. plex.tv assigns the hash.
2. Create an RSA-2048 key and a CSR with **exactly that subject**, SHA-256, no SAN, no extensions. PEM label `NEW CERTIFICATE REQUEST`.
3. `PUT .../certificate/csr?reason=missing|expiring&invalidIn=<seconds>` as multipart with one part `file`, without a file name, type `application/x-pem-file`. Any other form gives 422 "Blank CSR".
4. Poll `GET .../certificate/download` every 3 s, up to 90 s. 202 is pending, 200 is the certificate with its intermediate.

Renewal: in the last third of the lifetime (at least 7 days before expiry), on the refresh event, when the hash changed, or after a new claim. [E]

**Rate limit:** the CSR endpoint is limited per device (429, code 1003). ether waits at least 24 h, then longer. Comments mention servers that retried daily and were locked out for days. A lab must **persist the certificate and the identity** and not start from zero each run. [E]

Names look like `https://192-168-1-5.<hash>.plex.direct:32400`; public DNS resolves the name to the embedded IP. HTTP and TLS share one port; the server looks at the first byte. Minimum TLS 1.2. [E]

### 3.2 Which clients refuse plain HTTP

ether has no such list.

| Case | Behaviour |
|---|---|
| Self-signed certificate | Official apps do not trust it. ether only uses it as a fallback. [E] |
| No plex.direct certificate yet | With the mode "preferred", apps fall back to plain HTTP on the LAN. [E] |
| Plex Web from `https://app.plex.tv` | Needs HTTPS. With an unusable address it reports that the server cannot connect securely. [E for the message, I for the mixed-content reason] |
| Router with DNS-rebind protection | `*.plex.direct` does not resolve, secure LAN access fails. [E] |
| Own domain with a valid certificate | Works as a custom URL, without plex.direct. [E] |
| Server in Docker bridge mode | Publishes the container address. A custom URL `http://<host LAN IP>:<port>` is needed. plex.tv adds the secure variant. [E] |
| Apps set to insecure connections "never" | Refuse plain HTTP. [I] |

### 3.3 Manual and local connections without plex.tv

- ether documents no manual address entry in any official client.
- Some Android, Android TV and Roku versions have had a manual-connection setting under advanced options. It still expects a signed-in app. The current state must be checked per app. [I]
- For Plex Web on the LAN without plex.tv, see 2.6.

## 4. Offline operation and a fake plex.tv

### 4.1 What ether has

| Component | What it is [E] |
|---|---|
| `cmd/plexparity/plextv_fixture.go` | Minimal stand-in. One fixed owner token. Answers only user, features and user subscriptions; everything else is 404 and is recorded. Compares two server builds with synthetic clients. The registration loop is switched off |
| `internal/plextv/fake_test.go` | Full in-memory stand-in: PIN, claim, devices, servers.xml, connectivity, resources, access tokens, shares, users, certificate issue with its own CA, and typical error codes. The best model for our scope |
| `scripts/pms-baseline/pms-up.sh` | A **real, unclaimed PMS** (`plexinc/pms-docker`) in a Docker network without internet, plex.tv names pointed to loopback, the test host allowed without token |
| `internal/spike/` | Server mode that accepts any token as owner, for trying real apps on the LAN |
| `internal/conform/plex`, `cmd/conformdiff` | Comparison with recorded answers of a real PMS |
| `scripts/lab-play-gate/` | Play tests with real Android TV, Google TV and Fire TV devices against a claimed lab server |

**No official client runs against a fake plex.tv anywhere in ether.** Its real-app tests use the real plex.tv.

The baseline script proves that a real PMS can act as an offline reference. That is the most useful piece for us.

### 4.2 Clients against an unclaimed server

| Client | Unclaimed, offline | Basis |
|---|---|---|
| Synthetic client, `python-plexapi` with URL and token | yes | [I], our bridge decides about the token |
| Plex Web served from the same server, allowed network | yes | [E] for the mechanism |
| Plex Web from `app.plex.tv` | no, needs sign-in | [I] |
| Android, iOS, TV and console apps | no, or only in part | [I] |

"Accept any token" does **not** remove the claim for official apps. They still have to find the server.

### 4.3 Clients against a fake plex.tv

Everything in this table is [I] and the first thing to prove.

| Client | Redirect | Own CA | Estimate |
|---|---|---|---|
| Plex Web in Playwright/Chromium | host-resolver rules or request interception | yes, or ignore errors in the test browser | good |
| Plex Desktop | hosts file | system store, if not pinned | possible |
| Android/Android TV, emulator with root | hosts or DNS | needs the **system** store, apps ignore user CAs by default | possible, fails if certificates are pinned |
| Android, normal device | DNS | not possible without changing the app | no |
| iOS, tvOS | DNS | profile, if not pinned | uncertain |
| Roku, LG, Samsung, PlayStation, Xbox | DNS | no | no |

Plex Web files: do not put them in our repository. Take them at test time from the official PMS image or from `app.plex.tv`. ether inspected version 4.163.0 (`docs/research`).

Do not patch or redistribute the Android app. If it pins certificates, use the real plex.tv for it.

### 4.4 What the fake must implement

**Part A, for our bridge** (known precisely, from section 1 to 3):

1. `POST /api/v2/pins`, `GET /api/v2/pins/{id}`, plus a test hook "approve"
2. `GET /api/claim/token.json`, `POST /api/claim/exchange`
3. `GET /api/v2/user`, `GET /api/v2/features`
4. `PUT /devices/{id}`, `GET /devices.xml`, `DELETE /devices/{id}.xml`
5. `POST /servers.xml`, `PUT /api/servers/{id}/connectivity`
6. `GET /services/pubsub/servers` and the event stream, with a test hook "send event"
7. `GET /api/v2/resources`, which adds the plex.direct variants itself
8. `GET /api/v2/server/access_tokens`, `/api/servers/{id}/shared_servers`, `/api/v2/server/users` with variants
9. Certificate subject, CSR, download, signed by a test CA
10. Public IP lookup (`v4.plex.tv`)
11. DNS that resolves `a-b-c-d.<hash>.plex.direct` to the IP
12. Failure switches: 401, 403/1080, 406/1006, 422/1008, 429/1003, 404/1020, timeout, offline

It must be strict, for example reject a wrong CSR form and CGNAT addresses. Otherwise our bridge passes the tests and fails at the real service.

**Part B, additional, for official clients** [I]:

- the sign-in page, or a token put into browser storage beforehand
- `/api/v2/user`, `/api/v2/resources`, `/api/v2/home/users` and user switch, `/api/v2/features`
- harmless empty answers for the discover, metadata, community, watchlist and analytics hosts
- CORS for the web client
- **a log of every unknown request**: this shows what is still missing

Part B can only be found by observation. Best method: record one session of Plex Web with a test account against the real plex.tv (HAR), remove tokens and personal data, derive the list.

### 4.5 Recommended test stages

| Stage | Setup | plex.tv | Runs alone |
|---|---|---|---|
| 1. API | Bridge, fake plex.tv (A), synthetic clients | fake | yes, every run |
| 2. Reference | Same requests against an unclaimed real PMS, compare the structure | blocked | yes |
| 3. Plex Web | Headless browser, fake plex.tv (A+B) or tokenless LAN | fake | yes, once proven |
| 4. Real sign-in | Claimed lab bridge with test account, Plex Web and Android emulator | real | yes, after one approval |
| 5. Devices | TV, phone, console | real | no, or ADB for Android TV |

Stages 1 to 3 find most errors. **Only stages 4 and 5 can prove "official clients connect without errors".**

## 5. Policy, versions, limits

| Topic | Finding |
|---|---|
| Terms of service | `LEGAL.md`: the user is responsible for complying with the terms, including those of plex.tv. Clean-room work, not affiliated, no Plex code. [E] |
| Account risk | ether contains **no** explicit warning about blocked accounts. A server that presents itself as `Plex Media Server` is still a risk. Use a separate test account. [I] |
| Plex Pass | Never unlocked or simulated. Subscription and features are passed through from plex.tv. [E] |
| LAN streaming | Free in the official apps. [E] |
| Remote streaming | Plex Pass of the owner or Remote Watch Pass of the viewer. [E] |
| Live TV/DVR, downloads, webhooks | Depend on the owner's Plex Pass. [E] Relevant for us: live TV in the Plex apps needs a Plex Pass account to test |
| Presented version | `1.43.4.10903-e5521bd8c`, must have the form `N.N.N.N-hash`. The apps switch features by this version. Following newer versions is optional and can activate endpoints that do not exist (`compatibility.go`). [E] |
| Minimum PMS version | None documented. Start with a version for which we have reference recordings. The baseline image is newer, 1.43.5.11079: choose one version for both. |
| Client quirks | Roku crashes without section preferences in `/media/providers` (#652). Old Roku versions (before 6.4.2) lose tabs. [E] |
| Rate limits | Certificate: strict. Sharing and community endpoints: 429 possible. [E] |
| Hosting providers | plex.tv can refuse requests from data-centre addresses (`docs/hosting.md`). A home connection is fine. [E] |
| Client list | README names Apple TV, iOS, Android, Android TV, Fire TV, Roku, PlayStation, Xbox, LG, Samsung, VIDAA, Desktop and Web as working. [E as a claim of the project] |

## 6. Minimal plex.tv interactions for our bridge

In implementation order. "Must" means necessary for official apps on the LAN.

| # | Interaction | Level |
|---|---|---|
| 1 | Persistent machineIdentifier, separate setup identifier, fixed PMS version | must |
| 2 | PIN sign-in or claim code | must (one of them) |
| 3 | Claim exchange to the server token, owner check | must |
| 4 | `PUT /devices/{id}` with http LAN addresses, again on change and hourly | must |
| 5 | Synchronise access tokens (30 min), store hashes | must |
| 6 | Validate unknown tokens via user and resources, with cache | must |
| 7 | plex.direct certificate, HTTP and TLS on one port | must for `app.plex.tv`, strongly advised for the rest |
| 8 | Event stream (presence, certificate, sharing and token events) | must for correct online state; basic LAN access may work without it [I] |
| 9 | User, subscription, features every 6 h | must for a correct `/` |
| 10 | Unclaim with device removal | must for a clean lab |
| 11 | `servers.xml` with libraries | for sharing with friends |
| 12 | User details, home and restriction data | for several users |
| 13 | Connectivity check, UPnP, public address | only remote access |
| 14 | Own sharing API, discover, watchlist, webhooks | optional |

Not plex.tv, but part of the connection: `/identity`, `/`, CORS, GDM.

Steps 1 to 6 are the smallest set with which a native app can probably connect on the LAN. [I]

## 7. What the user must provide

### Needed before stage 4 (real plex.tv)

1. **A separate Plex account** for the tests, not the private main account. Free is enough for LAN.
2. **One approval**: confirm the PIN link in the browser, or supply a fresh `plex.tv/claim` code. It expires within minutes, so do it together. Passwords are never handed over.
3. **A test sign-in in Plex Web and in the Android emulator**, done once by the user. The browser profile and the emulator image are kept afterwards. The profile and the server token are secrets and stay out of git.
4. **Consent** to a server that registers as `Plex Media Server` at plex.tv (terms, account risk).

### Network

5. One fixed TCP port that is free on the test host. If a real PMS is in the same household, another port, also as public port.
6. The LAN address of the test host. With Docker in bridge mode it is needed as custom URL.
7. An exception for `plex.direct` in the router's DNS-rebind protection. On a FRITZ!Box this is an explicit setting. [I]
8. Outbound HTTPS to `plex.tv`, `*.plex.tv`, `*.plex.bz`.
9. For GDM: UDP 32410 and 32412-32414 and a host in the LAN, host network on Linux. Docker Desktop on Windows cannot do it. Not needed when the app uses plex.tv.

### Information and decisions

10. Is there a real PMS in the household or on the same account?
11. Which clients count? Suggested order: Plex Web, Android TV, Android, then the devices that really exist.
12. Is live TV in the Plex apps a goal? Then the test owner needs **Plex Pass**.
13. Are several users needed? Then a second free account and, if wanted, a Plex Home with one managed user with PIN.
14. Is remote access a goal? Suggestion: no, not in the first version.

### Not needed from the user

- Stages 1 and 2 need nothing: no account, no token, no port forwarding.
- The official PMS image and the Plex Web files come from public sources. Downloading them needs the user's OK.

### Lab rules

- Keep the data folder of the lab bridge permanently (identity, token, certificate).
- Never claim or request certificates in a loop. Automated runs use the fake.
- Remove tokens, e-mail addresses, public IPs and the hash from recordings before they are committed.
- Use a lab server of its own, not the production instance.

## 8. Open points to prove first

1. Does Plex Web start completely against a fake plex.tv (Playwright, own CA)?
2. Does the Android app accept a system CA in a rooted emulator, or does it pin?
3. Which current official apps still have manual address entry?
4. Does Plex Web from the official PMS image run against our bridge when it is served from our origin and LAN access without token is on?
5. Which requests does each client send to plex.tv after sign-in (HAR for part B)?
6. Do the native apps connect on the LAN without the plex.direct certificate and without the event stream?
