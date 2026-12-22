# Plex Bridge
mediastorm can also act as a Plex Media Server, so the official Plex apps can browse and play. Turn it on under **Admin → Integrations → Plex Bridge**, where its settings are too. It runs only while enabled, and every setting applies without a mediastorm restart.

Plex apps find a server through a Plex account. There are two ways to link one, and both can be used at the same time:

| | One account for everybody | People's own accounts |
|---|---|---|
| Who links | the admin, on the admin page | each user, for a profile of their own |
| Who gets in | the owner, their Plex Home and everyone the server is shared with at plex.tv, each with the profile the admin gives them | only the person who linked, always with that profile |
| Servers in Plex | one | one per linked profile |
| Port | `32400` | one from a range the admin sets (default `32420-32429`) |

The same profile, and even the same Plex account, may be used in both ways; the account then sees two servers.

## One account for everybody
**Link with Plex** opens plex.tv, where the owner approves the link. Then choose a profile for each person on the list; someone without a profile is refused, as is a profile whose account has expired or was deleted; the page says so. Sharing and Plex Home are managed at plex.tv, as for a Plex server.

## People's own accounts
1. On the admin page, turn on **People's Own Accounts** (off by default) and save. The admin needs no Plex account for this.
2. Users open **Settings → Profile** in the web app (`/watch`) with the profile to link, press **Link Plex account** and approve the link at plex.tv. mediastorm never sees the Plex password.
3. In the Plex apps, signed in with that account, the server appears as `<Server Name> (<profile name>)`.

- **Only for that profile:** each link is a Plex server of its own with its own identity, certificate and port. People it is shared with at plex.tv, and other members of the same Plex Home, are refused. **Access Without Sign-in** does not apply to it.
- **The number of ports is the limit.** A linked profile keeps its port, also over restarts. It moves to another one only when its port is no longer among those allowed.
- **The admin page lists** every linked profile with its Plex account, port, state and last error, and can remove a link.
- **Turning it off** (or the whole bridge) stops these servers but keeps the links, identities and ports, so turning it on again brings everything back. While it is off, users can still remove their link.
- **Links end by themselves** when the profile or its account is deleted or the profile moves to another account; plex.tv is told to forget the server. If it cannot be reached, mediastorm keeps trying for a week. Access ends at once in any case. An expired account is refused at once too; mediastorm deletes it within an hour, and its links end with it.
- **Failures stay separate:** a port that is taken or an error at plex.tv stops only the server concerned. A server whose port was taken is tried again every half a minute.

## Ports and addresses
- **Docker:** publish the main port and the range. The range must have the **same numbers on both sides**, because plex.tv hands the port out to the apps:
  ```yaml
  ports:
    - "7777:7777"
    - "32400:32400"
    - "32420-32429:32420-32429"
  ```
- **Published Addresses:** in a Docker bridge network mediastorm sees only the container's address, so enter the host's, such as `http://192.168.1.5:32400`. Own accounts use the same hosts, each with its own port. Without an entry the addresses of the machine itself are used.
- **From outside the home:** forward the ports in the router, again under the same numbers, and add the outside address to the published addresses. Everyone you let link an account opens one more port, so allow only as many as you need.

## Good to know
- Profiles that may record live TV can plan, change and cancel recordings from Plex apps that offer it; mediastorm does the recording. The official apps offer it only if the linked account has a Plex Pass.
- plex.tv learns the server name (with the profile's name for own accounts), its addresses and the server version, as from any Plex server. For own accounts the profile name goes to that person's Plex account only.
- Secure connections use a certificate from plex.tv per server. plex.tv limits how often one may be requested, so a new link can take a while until it has one; unlinking and linking the same profile again does not get around this.
- The files are in the cache directory under `plex_bridge/`: the shared link directly in it, own accounts in `own_accounts.json` and `own/`. They hold access tokens, so treat a backup like a password.
