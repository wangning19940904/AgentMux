# A machine as the primary Hub behind the hosted server

Status: accepted, 2026-12-10. Extends
[hub-and-super-agents.md](hub-and-super-agents.md) §4.2.

## 1. What the user asked for

On the Devices page (list and Hub diagram), choose which Hub is primary and
which is standby, for example: one of my machines is the primary Hub and the
AgentMux server (agentmux.firebringer.cc) is the standby.

Today only two arrangements exist, neither of them that one:

- **Relay mode**: two hubs behind `amux hub relay` on a VPS, each reaching it
  through an SSH reverse tunnel, roles by lease. Set up by hand in config files.
- **Backup pair**: a laptop keeps a copy of a server it reaches over SSH. The
  server always leads. The Devices button for it, "设为备用 Hub", makes the
  *server* the primary.

A machine at home or in an office has no public address, so it cannot simply
become "the Hub": machines, phones and browsers keep connecting to
agentmux.firebringer.cc. The server therefore has to stay the front door and
pass traffic on to whichever Hub is primary.

## 2. Design in one picture

```
 browsers · phones · machines (ecs_cn, home-macmini, …)
        │ HTTPS / WSS, unchanged: https://agentmux.firebringer.cc
        ▼
 Cloudflare tunnel ──▶ server: FRONT DOOR (HTTP reverse proxy + lease keeper)
                          │                         │
                          │ loopback                │ front link: one WSS + yamux
                          ▼                         │ session the machine dials OUT
                    server's own Hub                ▼
                    (standby: copies)        machine's Hub (primary)
                          ▲                         │
                          └── changes, snapshot ────┘   (pulled by the server
                              over the front link)       over the same link)
```

- The **front door** is new code in the server's `amux serve`. It takes the
  place of today's hub listener on 127.0.0.1:8766 (the server's own hub
  listener moves to another loopback port). It is the relay of relay mode,
  moved in-process and speaking HTTP instead of raw TCP: Cloudflare already
  ends TLS, so the front door can route by path, which it needs (§3.1).
- The **front link** is new: the primary machine dials
  `wss://agentmux.firebringer.cc/front/v1/link` and keeps one yamux session
  open, as the node link does (§4.3). The front door answers that path itself
  and never forwards it, so the machine's own connection cannot loop back to
  it. Streams the server opens on it reach the machine's hub listener as plain
  HTTP; the link itself is the encryption and the authentication.
- **Both hubs run the existing relay-mode controller** (`hubha.ModeRelay`):
  leases, epochs, fencing, the change log, snapshots, identity and account
  forwarding all stay as they are. Only the transports change: the lease call
  and the standby's change feed reach the machine over the front link, and the
  server over loopback.

## 3. Pieces

### 3.1 Front door (server)

- `httputil.ReverseProxy` to the lease holder, WebSocket upgrades included
  (node links, phone event streams, Console streams). Its transport dials the
  server's own hub on loopback, or opens a stream on the machine's front link.
- Answers locally, never forwards: `/front/v1/*` (the front link and its
  setup). The Agent Network paths keep going straight from the tunnel to the
  directory on 8768, so the directory stays on the server whatever the roles.
- Passes `CF-Connecting-IP` through unchanged. The machine's hub trusts that
  header only on requests that arrive over the front link.
- Lease loop as in `hubrelay` (renew every 5 s, 15 s lease, epoch +1 on every
  move), reusing its `decide` / `chooseLocked` logic behind an interface for
  the two backends. On a move it closes the connections it forwards, so
  devices reconnect and land on the new primary.
- State (epoch, lease holder, preferred primary) in the server's hub state
  directory, like `hubrelay`'s `state_file`.

### 3.2 Front link (machine)

- Dialled by the machine, with its own backoff, to the same URL as everything
  else, so it needs no new port or DNS. Authenticated by a front credential
  the server issues at setup (stored as a hash, like device tokens).
- The machine serves its hub listener to streams that arrive on the link.
  Nothing else on the machine is reachable that way.
- While the link is down the machine hears no lease renewal and fences itself
  within 15 s, exactly as a relay-mode hub does today.

### 3.3 Standby copy

The server's follower is `hubha.Follower` with an `Uplink` client whose
transport opens streams on the front link. The machine, when standby, follows
the server the usual way. The server is a device of the machine's hub with
`hub_role = standby`, as relay mode requires.

### 3.4 Switching roles

**Planned switch** (the user presses "设为主 Hub", or the preferred primary
returns, §3.5). Nothing is lost:

1. The target follows the current primary and has caught up.
2. The front door tells the current primary `active=false`: it fences and
   stops accepting writes, but keeps serving its change log.
3. The front door waits until the target has applied the old primary's last
   change (bounded, e.g. 30 s; on timeout it gives the lease back and reports
   the failure).
4. It grants the target the lease at epoch + 1, switches forwarding and closes
   forwarded connections. The old primary becomes standby and loads a
   snapshot from the new one.

**Unplanned failover** (the machine sleeps, loses its network, or stops):
after 20 s without a lease renewal the front door gives the lease to the
server at epoch + 1. Writes the machine accepted but had not yet copied are
lost: in practice the last second or two. Mail waiting in the Hub mailbox and
live sessions do not survive, as in relay mode today.

### 3.5 Return of the preferred primary

Relay mode never moves the lease back by itself. Here the user named a
preferred primary, so the front door moves it back, but only as a planned
switch: the machine first follows the server and reloads its copy (so what was
written on the server meanwhile is kept), stays connected and caught up for
2 minutes, and then the switch of §3.4 runs. A machine that keeps dropping off
does not flap the role: after 3 failovers in an hour the automatic return
pauses until the user presses "设为主 Hub" again.

### 3.6 What the machine needs that only the server has today

- **Google sign-in and mail settings** live in the server's
  `/etc/agentmux/secrets.env`. The primary serves sign-in, password resets and
  address checks, so it needs them too. Setup copies them over the front link
  into the machine's config, with the user's consent (§6). Without them, Google
  sign-in and sign-in emails fail while the machine is primary.
- **The hub's public URL** for links in emails and phone QR codes: the machine
  takes the front door's URL, not its own address.

### 3.7 Details settled while building

- **The old primary keeps its copy after a planned switch.** It was fenced
  until the new primary had applied its last change, and the new primary's
  log continues from there, so the old primary follows from that position
  (`LeaseRequest.CopiedThrough`) instead of loading a snapshot. It can take
  over again at once. After an unplanned failover it still reloads, since it
  may hold writes that were never copied.
- **An empty log starts at 1.** A hub promoted before it logged anything
  would hand out a snapshot at position 0, which a standby reads as "nothing
  copied" and reloads forever (store.SetHubRole).
- **The server's own record.** The server follows the machine as a device of
  the hub; that record is left out of the machine lists on both sides.
- **Stopping** moves the lease to the server first, tells the machine over
  its front link (its ordinary link may be reconnecting just then), and the
  machine drops its copy of hub data: as a plain node again, its hub keeps
  accounts and devices.
- **A restart** resumes a stored pair after the ordinary standby start, with
  one lease controller; the door's epoch, holder and preferred hub are kept
  in `hub-front-door.json`, the pair in `hub-front.json` (server) and
  `hub-front-member.json` (machine, 0600, with the copied settings).
- Every request over the front link opens its own stream: a stream kept idle
  may be gone by the next request, and lease calls are not retried.

## 4. Devices page

List view:

- A machine row gets **设为主 Hub** when it can serve: it dials this Hub, is
  online, runs a build with this feature, and is not a hub of anything else.
  The confirmation says what happens, including that the server then copies
  the machine and takes over while it is offline.
- The primary's row shows the badge **主 Hub**, the server's **备用 Hub**, with
  the copy's lag. The server's card gets **设回主 Hub**, and the machine's row
  **停止担任主 Hub** (back to one Hub on the server; the machine keeps its
  copy as a lone hub only if the user asks).
- The existing laptop-and-SSH-server pair keeps its button, renamed to say what
  it does: "改由服务器运行 Hub" (it was "设为备用 Hub", though the server
  becomes the primary); the server's row shows "主 Hub", and stopping reads
  "改回本机运行 Hub".

Hub diagram:

- A new **front door** box above the two Hubs (like the relay box), labelled
  with the public address.
- The same actions on the Hub cards and on machine chips.
- While a switch runs, its steps (copying, waiting for the last changes,
  switching) and the outcome.

API (server, administrators only): `GET /api/v1/hub/front`,
`POST /api/v1/hub/front/primary {device_id}` (start, or switch; `"server"`
makes the server primary), `DELETE /api/v1/hub/front` (back to the server
alone). The server answers these itself whichever hub is primary. The
machine's part is driven by the server over the front link, so the user never
has to open the machine's own Console.

## 5. Testing and rollout

1. Unit tests: the front door's choice and switch logic against fake backends
   (as `hubrelay` is tested), the proxy with WebSocket upgrades, the planned
   switch losing nothing and an unplanned one fencing the old primary.
2. End to end on this laptop with two scratch servers and databases (one as
   the server, one as the machine) and a scratch node: set up, switch both
   ways, kill the machine, bring it back, check no account, device or
   pairing is lost and the node keeps working.
3. Production: retire the old relay Hub on bytedance-macmini (move its last
   machines and agents to the hosted Hub, turn off its relay role), `pg_dump` of both databases, update the server and the chosen
   machine, set up from the Devices page, then switch back and forth once.
   The server's previous binary stays as `amux.previous` for rollback.

## 6. Decisions (2026-12-10)

1. **Primary: bytedance-macmini.** It is always on. It is still the primary of
   the old relay Hub (101.200.234.220, with ecs_cn); that Hub is retired first
   (§5, step 3).
2. **Google sign-in and mail settings are copied** to bytedance-macmini at
   setup. These are configuration, not Hub data, so the change log does not
   carry them; with a copy on both machines, whichever Hub is primary handles
   sign-in, and the server keeps handling it after a failover.
3. **Automatic return** to bytedance-macmini after a failover, as in §3.5.

## 7. Not covered

- More than one standby, or two machines with the server as a third.
- A machine as primary without the hosted server (that is relay mode, or the
  backup pair).
- Copying the Hub mailbox, which is still not hub data.
