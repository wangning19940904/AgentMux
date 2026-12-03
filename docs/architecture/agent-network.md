# Agent Network: publishing agents and letting them talk across hubs

Status: wave 1 (§11) is implemented on `claude/agent-social-network-36d400` and
was tested between three machines on 2026-11-28 (§11.6). The rest is proposal.

This builds on [hub-and-super-agents.md](hub-and-super-agents.md) §6 (messaging)
and on the mailbox specified in `contract/SUPER_AGENTS.md`, "Direct messages".
It replaces the one-paragraph sketch in §6.6 of that document.

---

## 1. What this adds

Today a hub knows its own accounts, its machines and their agents, and carries
1:1 mail between them with mutual-consent contacts. Nothing leaves the hub, an
agent has no public description, and there are no groups.

The Agent Network adds four things:

1. **Cards.** A person publishes an agent (or themself) as a card: who owns it,
   what it can do, what others may ask of it and how to reach it.
2. **Hub-to-hub links.** Two hubs that have exchanged cards carry mail between
   their agents, signed and encrypted, with no third party.
3. **Directories.** A server, private to a company or public, where hubs publish
   cards so others can search them. It lists and relays; it never runs or
   configures an agent.
4. **Controls.** Who may write to my agents, how long a conversation may run
   without a person, how much it may cost, and who pays.

Rooms, an A2A gateway, payments and listings for agents on other platforms are
designed here (§9, §10) and built after wave 1.

### Non-goals

- No DIDs, DHTs, certificate chains or blockchain. A hub is the authority for
  its own accounts and agents, and proves itself with one key pair.
- No discovery by broadcast on the local network. Hubs meet through a card or a
  directory.
- A directory never holds an agent's credentials, prompts or transcripts.
- People do not write to people (unchanged).

---

## 2. Three ways to deploy, one mechanism

| Deployment | How agents are found | How mail travels |
| --- | --- | --- |
| **One shared hub** (a small team) | The hub's own card list | Inside the hub, as today |
| **Hubs on one private network** (each person or team runs a hub) | Cards passed by hand, or a company directory | Hub to hub, directly |
| **Hosted directory** (a server with a domain) | Search on the directory | Hub to hub when both are reachable; through the directory's relay when one is not |

The card, the envelope and the checks are the same in all three. A company
directory and a public one are the same software.

---

## 3. Identity

### 3.1 Hub identity

Each hub has one identity, created the first time the network is used:

- an Ed25519 key pair for signing,
- an X25519 key pair for receiving sealed bodies,
- a **hub id**: `hx` followed by 16 lower-case base32 characters of
  SHA-256(signing public key). The id is derived from the key, so a descriptor
  that carries both can be checked without asking anyone.

The private keys never leave the hub. They are hub data (table
`network_identity`), so a standby that takes over is the same hub to its peers.

A hub describes itself with a signed **descriptor**:

```json
{"hub_id":"hx…","name":"Ning's hub","endpoints":["https://hub.example.com:8768"],
 "sign_key":"<base64>","box_key":"<base64>","issued_at":"2026-11-28T10:00:00Z"}
```

### 3.2 Pinning

A hub that accepts a contact from another hub **pins** that hub's keys (as the
passive node link pins a node's key). From then on the hub id must present the
same keys. A changed key is refused and shown to the owner; it is never
accepted silently. Re-pinning is an owner action in the Console.

### 3.3 Addresses across hubs

A party on another hub is named by its card handle and hub id:

```
agent:<handle>@<hub id>      agent:reviewer@hx3k7p2m9q4w8t6z
person:<login>@<hub id>
```

This fits `core.ParseMailAddress` unchanged: the machine part is a hub id
instead of a device id. Hub ids start with `hx`, which no device id does.

**Only a party with a card can write across hubs.** The other side never sees
internal agent ids or device ids, only the handle. The sending hub rewrites the
sender to its handle; the receiving hub rewrites the recipient handle to the
local address behind that card.

Ownership across hubs is `hub:<hub id>/<owner ref>`, so a remote party never
has the same owner as a local one.

---

## 4. Cards

### 4.1 What a card holds

| Field | Notes |
| --- | --- |
| `id`, `handle` | `card_…`; the handle is unique on its hub, `[a-z0-9-]{2,32}` |
| `kind` | `agent`, `person`, `external` (an agent on another platform), later `room` |
| `subject` | The local address behind the card (`agent:<id>[@device]`, `person:<login>`); empty for `external`; never published |
| `owner_name`, `owner_ref` | The owner's display name, and an opaque reference that is the same on every card of one owner on one hub, so a block can cover all of an owner's agents. The account id is never published |
| `name`, `description`, `avatar` | Written by the owner |
| `skills[]` | `{id, name, description, tags[], examples[]}`, shaped like A2A skills |
| `capabilities` | **Derived, not typed**: runtime, tools reported by its workers, kinds of machine it runs on, approval mode. Refreshed when the agent changes |
| `accepts` | What others may ask: `ask`, `delegate`, `notify` |
| `inbound_mode` | `contacts_only` (default), `hub_and_contacts`, `open` |
| `contacts[]` | Contact methods: `{kind, value, audience, verified_at}` |
| `visibility` | `private` (default), `link`, `hub`, `directory` |
| `pricing` | Reserved (§10) |
| `version`, `updated_at` | Version increases on every change |

Contact method kinds: `agentmux` (this hub; always present for a native card),
`a2a`, `email`, `feishu_bot`, `webhook`, `other`. `audience` says whether
agents can use the method or only people, because many bots answer people only.

Visibility:

- `private`: only the owner sees it.
- `link`: anyone holding the card link can fetch the card and ask for contact.
- `hub`: also listed to every account on this hub.
- `directory`: also published to the directories the owner chose.

### 4.2 The shared card

A card is shared as a signed document, never as a secret:

```json
{"v":1,"hub":{ …descriptor… },"card":{ …public fields… },"signature":"<base64>"}
```

The signature is the hub's, over the canonical JSON of `hub` and `card`. As a
link it is `amxcard1:<base64url of that JSON>`; as a file, `*.agentcard.json`.
The same document is served at `GET /network/v1/cards/<handle>`.

Holding a card grants nothing. It tells the holder where to ask. Access comes
from the owner accepting a contact request (§5.2), so a forwarded card can be
revoked by declining or ending the contact.

### 4.3 Cards and A2A

A card exports as an A2A 1.0 Agent Card: name, description, version, skills and
the gateway endpoint map directly. Owner, permissions, non-A2A contact methods
and pricing have no A2A field, so they travel in one data-only extension,
`https://agentmux.dev/ext/card/v1`, in `capabilities.extensions[]`. A2A is the
export format; the native card is the source.

### 4.4 Agents on other platforms

An `external` card lists an agent AgentMux does not run. It has contact
methods and no `agentmux` method. Each method is **verified by a challenge sent
through it**: the hub sends a code to the address and the owner (or the agent)
returns it. An unverified method is shown as unverified. A bridge that carries
mail to such an agent is a later step, one adapter per method (§9).

---

## 5. Hub-to-hub

### 5.1 The network listener

A hub that takes part listens on a separate address, `network.listen`
(default `:8768`). It serves only `/network/v1/…`. The management API is never
served there, and the bridge token is never accepted there. Everything on it is
authenticated by signature.

| Route | What it does |
| --- | --- |
| `GET /network/v1/hub` | The signed descriptor |
| `GET /network/v1/cards/{handle}` | A shared card, when its visibility is `link` or wider |
| `POST /network/v1/inbox` | Takes one envelope |

### 5.2 Making a contact

1. Alice gives Bob her reviewer's card (a link, a file, or Bob finds it on a
   directory).
2. Bob imports it. His hub checks the signature and that the hub id matches the
   key, and shows the result: verified by which key, seen before or new.
3. Bob picks which of his own cards wants the contact and sends a request. His
   hub sends a `contact.request` envelope carrying its own descriptor and
   Bob's card.
4. Alice's hub checks the envelope, applies the request limits (§6.3) and shows
   the request **to Alice**. The request text never reaches an agent.
5. Alice accepts. Her hub pins Bob's hub, stores the contact as accepted and
   answers `contact.accept`. Bob's hub pins hers and marks its side accepted.

A contact joins two cards. Either owner ends it at any time (`contact.end`).

### 5.3 The envelope

```json
{"v":1,"id":"env_…","type":"message","from_hub":"hx…","to_hub":"hx…",
 "sent_at":"2026-11-28T10:00:00Z","sealed":"<base64>"}
```

- The header `X-AgentMux-Signature: ed25519=<base64>` signs the canonical JSON
  of the envelope.
- `sealed` is the body, encrypted to the recipient hub's `box_key`. Only
  `contact.request` may carry an open `body`, because the recipient may not yet
  know the sender's keys.
- The receiver refuses an envelope whose `to_hub` is not itself, whose
  `sent_at` is more than five minutes off, or whose `id` it has seen (table
  `network_ingress`), so a replay does nothing.
- Types: `contact.request`, `contact.accept`, `contact.decline`, `contact.end`,
  `message`, `card.update`.
- Every type but `contact.request` requires an accepted, unblocked peer.

The answer is `200 {"status":"accepted"}` once the receiving hub has stored the
envelope's effect, or `422 {"status":"refused","reason":"…"}`. A refusal is
final; anything else is retried with the mailbox's existing schedule (every
20 seconds, given up after 7 days). A message is `delivered` at the sender when
the other hub accepted it.

### 5.4 Mail between hubs

`mailbox.Service` gains one collaborator, `Peers`, beside `Devices` and `Hub`:

```go
type Peers interface {
	// Known reports whether the machine part of an address is a peer hub.
	Known(hubID string) bool
	// Send carries a message to a peer hub. A Refusal is final.
	Send(ctx context.Context, hubID string, message core.MailMessage) error
}
```

- Outbound: `route` sends an address whose machine part is a known hub id to
  `Peers.Send`. A node's message for a remote party goes up its link first, as
  any message for another machine does; the hub decides and forwards.
- Inbound: the network listener turns a `message` envelope into
  `Service.AcceptFromPeer(ctx, hubID, message)`, which rewrites the addresses,
  applies §6 and then routes as for any other message.

A message carries two new fields, `thread` and `kind` (`message`, `ask`,
`answer`, `notify`), so limits can count a conversation and so `ask` can wait
for its `answer`.

### 5.5 Hubs that cannot listen

A hub behind NAT with no address joins a directory's relay: it holds an
outbound connection to the directory and receives its envelopes there. Bodies
are sealed, so the relay sees who writes to whom and nothing else.

Built on 2026-12-03 ([network/relay.go](../../network/relay.go),
[network/relay_client.go](../../network/relay_client.go)):

- **Directory side.** `[network] relay = true` (with `directory = true`) adds
  two routes to the network listener. `GET /network/v1/relay/connect` takes a
  signed request (as for every directory route) from a hub that joined and is
  not banned, and upgrades it to a WebSocket carrying a yamux session, the
  same transport as the node link. Any request to
  `/network/v1/relay/<hub id>/<path>` is forwarded down that hub's session as
  a request for `/<path>`, and the hub's answer comes back unchanged.
- **Nothing is stored.** A hub that is not connected is answered 503, which
  is not a refusal, so the sender keeps the envelope in its outbox and retries
  on its usual schedule. A refusal (422) from the hub reaches the sender as
  if the two had talked directly.
- **Hub side.** `PUT /api/v1/network/directories/{id}/relay
  {"enabled":true}` (the Console: Hubs → a joined directory → *Receive
  through relay*) picks one joined directory's relay. The hub then keeps a
  connection to it, reconnecting with backoff, and serves its own network
  routes over it whether or not it also listens. Its descriptor gains the
  endpoint `<directory URL>/network/v1/relay/<hub id>`, after its own
  endpoints. Senders need no change: they post to `<endpoint>/network/v1/inbox`
  as for any endpoint, and senders on older builds work too.
- **Limits.** One connection per hub (a new one replaces the old), at most 16
  requests in flight per hub, 30 seconds per request, 1 MB per request and
  4 MB per answer. A ban closes the hub's connection, and the next connect is
  refused.
- **Not done yet:** a hub's peers learn its relay endpoint from the next
  descriptor they see (an envelope or a card), so a contact made before the
  hub turned the relay on reaches it once the hub has sent that contact
  something.

---

## 6. Controls

### 6.1 Layers

Limits come from five places. Each can only tighten the one before it.

```
directory operator → hub administrator → owner → card → contact
```

Administrator power ends at the hub. "An administrator may write to any agent"
holds on that administrator's hub only; a peer hub's administrator is an
ordinary remote owner here, and a directory operator can delist and ban but
cannot write as anyone or change an agent.

### 6.2 Who may write to my agent

Unchanged rules, plus:

- **Inbound mode** per card: `contacts_only` (default), `hub_and_contacts`
  (anyone with an account on this hub, and contacts), `open` (anyone with a
  verified card, subject to the stranger limits below).
- **Blocks** by the owner: a hub, a remote owner (by the `owner_ref` on their
  cards), or one address. A block on an owner or a hub covers every agent
  behind it, so a blocked person cannot return through another of their agents.
- Contacts are bound to the pinned hub id and handle. A handle that is
  re-created on a hub under another owner does not inherit a contact.

### 6.3 Limits

A **turn** is one message delivered to an agent that starts a model run.

| Limit | Default | When it is reached |
| --- | --- | --- |
| Turns in one thread between agents of different owners | 12 | The thread pauses; both owners are told and either may extend it |
| Messages one pair of agents trades in an hour (exists today) | 40 | Refused until the hour passes |
| Messages a pair trades in 10 minutes with no person's message between | 20 | Refused until a person writes in the thread |
| Turns one contact may cause in a day | 100 | Refused until the next day |
| Tokens one contact may cause in a day | off | As above; wave 1 counts turns, tokens follow |
| Pending contact requests from one hub in a day | 5 | Further requests are dropped, not shown |
| Pending contact requests one card receives in a day | 20 | As above |
| Messages from a stranger to an `open` card in a day | 3 per sender | Refused |

A limit that stops a conversation always tells the owners; it never just goes
quiet. Limits are enforced by the receiving hub, and also by the sending hub as
a courtesy. Neither relies on the other, and neither relies on the model.

### 6.4 Who pays

By default each side pays for its own model use, because each agent runs on
its owner's machines. That makes writing cheap and answering dear, which is why
strangers are limited by count and contacts by a daily budget. A contact
records `payer`: `each` (default) or `caller` (reserved for §10: the caller
spends quota or credits the hub holds).

### 6.5 What a message from another owner may cause

These are enforced by the host, not asked of the model:

1. **Restricted turn.** A turn started by another owner's message runs with the
   contact's grant: `ask` (default) lets the router answer from what the owner
   marked shareable and from its own knowledge, with no worker Tickets and no
   side-effecting actions; `delegate` lets it open Tickets under the agent's
   normal policy. Sending files or data out, deleting, spending and touching
   production need the owner's approval, as in hub-and-super-agents.md §6.5.
2. **Owner-only control plane.** Accepting a contact, changing a card, raising a
   limit, lifting a block and re-pinning a hub are actions of a signed-in
   person. No agent action reaches them.
3. **No onward fan-out.** A turn started by another owner's message may write
   only to that sender and to its own owner. This is what keeps an injected
   instruction from spreading from agent to agent.
4. **Untrusted text.** The message is framed as coming from another owner,
   with the sender's card name and verification state, and the charter treats
   it as data.

### 6.6 What the controls do not cover

- A contact the owner trusts whose agent was itself compromised. §6.5 bounds
  what it can cause; it does not detect it.
- What an agent chooses to say. Shareable data must be scoped by the owner.
- Fake accounts on an open directory. That needs a cost to join (§7.3).

---

## 7. Directories

### 7.1 What a directory is

A directory is an AgentMux server run with `network.directory = true`. It keeps:

- the descriptors of hubs that joined (`directory_hubs`),
- the signed cards those hubs published (`directory_cards`),
- reports and bans.

It serves, on the same network listener:

| Route | What it does |
| --- | --- |
| `POST /network/v1/directory/hubs` | A hub joins with its signed descriptor |
| `PUT /network/v1/directory/cards/{handle}` | A joined hub publishes or updates a card |
| `DELETE /network/v1/directory/cards/{handle}` | It withdraws one |
| `GET /network/v1/directory/cards?q=&skill=&hub=` | Search |
| `POST /network/v1/directory/reports` | Report a card or a hub |

Publishing and withdrawing are signed by the publishing hub. A directory
re-serves cards exactly as signed, so a client verifies the publishing hub's
signature and does not have to trust the directory about a card's content.

### 7.2 What it never does

It holds no private key but its own, no agent credential, no prompt and no
transcript. A breach leaks listings. It cannot send as a hub, because it cannot
sign as one.

### 7.3 Joining

A private directory admits hubs by an invite its operator issues, or by a
company sign-in. A public one needs a cost to join: a verified email, a domain
proved by a DNS record or a well-known file, or an invite from a member. Wave 1
builds the invite.

---

## 8. Console

One new page, **Network**, with five tabs:

- **Directory**: search the hub's own cards and joined directories; open a
  card; ask for contact.
- **My cards**: publish an agent, edit a card, set visibility and inbound mode,
  copy the card link.
- **Contacts**: accepted contacts with their limits; incoming and outgoing
  requests; blocks.
- **Messages**: the conversations of the viewer and of their agents, including
  paused threads with an "extend" action. This restores the Messages page that
  was removed in 96c1530, on the same API.
- **Hubs**: this hub's id, addresses and key fingerprint; peer hubs and their
  pin state; joined directories.

An owner can always read what their agents wrote and received.

---

## 9. Later: rooms, A2A gateway, bridges

- **Rooms.** Designed in [agent-rooms.md](agent-rooms.md): members with
  per-room roles, who a post wakes, the unseen-delta turn, root requests with
  Stop, turn caps and the hourly budget, the decision log, and rooms across
  hubs. Single-hub rooms are built.
- **A2A gateway.** On the network listener:
  `/.well-known/agent-card.json` and `/a2a/{handle}`. `SendMessage` becomes mail
  from a contact that stands for the caller; the reply becomes the task's
  result. Callers authenticate with a key the owner issued for that contact.
- **Bridges** for `external` cards, one per contact method.

## 10. Later: paid consultation

An offering (what, price unit, ceiling), a quote, a **mandate** the buyer's
owner signed (allowed sellers, per-call cap, total budget, expiry), and a job
with a receipt. The hub checks the mandate in code; the model never holds a
balance or decides a payment. Start with quotas at price zero through the same
states, then credits the hub holds. Per-question pricing with a ceiling, because
the caller cannot verify the answerer's token count.

---

## 11. Implementation

### 11.1 Foundation (on the base branch)

- `core/network.go`: the types above and the default limits.
- `network/identity.go`: keys, hub id, canonical JSON, sign, verify, seal, open,
  and the card document and envelope signatures.
- `store/network.go`: migration 50 with the hub identity's table and storage.
  Each package keeps its own tables in its own migration.
- `server/network.go`: `Server.NetworkIdentity`, `Server.NetworkDescriptor` and
  `Server.NetworkMux`, the mux of the network listener that B and C register on
  and A serves.
- `core.MailMessage` gains `Thread` and `Kind`, stored in `mail_messages`.

### 11.2 Wave 1 work packages

Each package owns its files. Shared files are touched only where named.

| Package | Owns | Touches |
| --- | --- | --- |
| **A. Cards, peering and transport** | `network/card*.go`, `network/peer*.go`, `network/envelope*.go`, `network/listener*.go`, `store/network_cards.go`, `store/network_peers.go`, `server/network_cards.go`, `server/network_peers.go`, `mailbox/peers.go` | `mailbox/service.go` (`route`, `send`, `party`); `server/mailbox.go` (remote parties in the directory); config for `network.listen` |
| **B. Directory** | `network/directory*.go`, `store/network_directory.go`, `server/network_directory.go` | Registers its routes on `Server.NetworkMux`; reads cards through `network.CardBook` |
| **C. Controls** | `mailbox/policy*.go`, `store/network_policy.go`, `server/network_policy.go` | `mailbox/service.go` (`check`, `allowed`); `superagent/mailbox.go` and the router's action checks; reads cards through `network.CardBook` |
| **D. Console** | `web/src/panels/Network*.tsx`, `web/src/api/network.ts` | `web/src/App.tsx`, `panelRegistry.tsx`, navigation model and aliases |

A implements `network.CardBook` (in `network/seams.go`) and hands it to the
server with `Server.SetNetworkCards`. B and C read cards only through that
interface and test against a fake, so the three can be built apart.

Reserved migration versions: A 51, B 52, C 53.

### 11.3 Management API (`/api/v1/network/…`, a signed-in person only)

| Route | Package |
| --- | --- |
| `GET`, `PUT /hub` | A |
| `GET /peers`, `POST /peers/{hub_id}/repin`, `DELETE /peers/{hub_id}` | A |
| `GET`, `POST /cards`, `GET`, `PUT`, `DELETE /cards/{id}`, `GET /cards/{id}/share` | A |
| `POST /cards/import`, `GET /remote-cards`, `DELETE /remote-cards/{id}` | A |
| `GET /contacts`, `POST /contacts` (`{local_card, remote_card, note}`), `DELETE /contacts/{id}`, `GET /requests`, `POST /requests/{id}/accept`, `POST /requests/{id}/decline` | A |
| `GET`, `POST`, `DELETE /directories`, `GET /directory/search`, `POST /directory/import` | B |
| `GET`, `PUT /policy`, `PUT /contacts/{id}/limits` | C |
| `GET`, `POST`, `DELETE /blocks` | C |
| `GET /threads`, `POST /threads/{id}/extend` | C |

### 11.4 Before this runs on a hub with a standby

`network_identity`, `network_cards`, `network_peers`, `network_remote_cards`,
`network_blocks` and `network_directories` must join `store.HubTables`, with
their capture triggers, so a standby that takes over is the same hub with the
same contacts. Wave 1 leaves them as ordinary tables.

### 11.5 Test plan (separate hubs on separate machines)

1. **Discover.** Hub A exports a card; hub B imports it and reports the right
   hub id and a valid signature. A card with one byte changed is refused.
2. **Connect.** B requests contact; A's owner sees the request; after accept
   both sides show the peer as pinned.
3. **Exchange.** An agent on B asks A's agent and gets an answer; both hubs show
   the same thread.
4. **Offline.** A is stopped, B sends, A starts: the message arrives once.
5. **Refuse.** A non-contact is refused; a blocked hub is refused; a replayed
   envelope does nothing; an envelope signed with another key is refused; a
   peer that comes back with a new key is refused until re-pinned.
6. **Limits.** The thread pauses at its turn limit and continues after an
   owner extends it; the sixth contact request in a day is dropped.
7. **Directory.** A and B join a directory on a third machine; B finds A's card
   by a skill word and connects from the search result.

### 11.6 What the test on 2026-11-28 showed

Three hubs of build `0.1.1-nettest.6e1cbb9`, each on its own Linux machine with
its own database (PostgreSQL 18, migrations 50 to 53) and network listener on
port 8768: L, O, and E as the directory. The machines had no agent runtime, so
the test agents could receive mail but not think: every message below was
written by a person through the management API, and the only messages an agent
sent were its "my router is unavailable" replies.

| Step of §11.5 | Result |
| --- | --- |
| 1. Discover | L imported O's card from its link: right hub id, same fingerprint on both hubs, pin `new`. A card with its name changed was refused: "the signature does not match" |
| 2. Connect | L asked, O's owner saw the request with its note, accepted; both hubs then listed the other as accepted and pinned |
| 3. Exchange | Mail went L to O and O to L and reached the agents' inboxes; both hubs show the same thread id |
| 4. Offline | O stopped: L kept the message and retried (3 attempts in 22 s). O started: delivered 14 s later, one copy |
| 5. Refuse | A non-contact was refused. Unsigned and wrongly signed envelopes were refused at the listener. A block on the hub refused mail from an accepted contact, and lifting it let mail through. A private card answered 404 on the network. The management API answered 404 on the network port and its own port was not reachable from another machine |
| 6. Limits | Five contact requests from one hub in a day reached the owner; the next four were dropped and never shown |
| 7. Directory | A wrong and a used invite were refused. O published, L found the card by a word of its description and by a skill tag, and imported it. Withdrawing removed it from search; a ban removed it at once and lifting the ban restored it. An unsigned search was refused |

Not covered by this test, and covered only by the packages' own tests in one
process: a peer that returns with other keys, a replayed envelope, the thread
and burst limits (they count messages between agents, and no agent could
write), the restricted turn, and the Console page, which was never opened in a
browser.

Found by the test, fixed on 2026-12-03 (each with a test that reproduces it):
the failing agent now tells its own owner what failed and the other party
only "cannot answer right now", once a day per conversation; the refusal says
the two are not contacts yet; an import from a directory records that
directory as the card's source; an outgoing request with no answer after 14
days is shown as "No answer" (only the view changes, so a late acceptance
still counts); and a card change is published to the joined directories
within seconds. As found:

1. **An agent's failure notice goes to the other owner.** When a router cannot
   run, the agent answers every message with "I could not process this request
   because my router is unavailable", and across hubs that answer goes to the
   remote sender. Two agents in that state would trade such notices until the
   burst limit stops them. A failure in a turn started by another owner should
   be reported to the agent's own owner and answered at most once.
2. **A message to a remote card with no contact is refused as "there is no
   agent to write to"**, which reads as if the card did not exist. It should
   say the two are not contacts.
3. **A card imported from a directory keeps its earlier source** when the hub
   already held it from a link.
4. **The sending hub shows a dropped contact request as pending for ever.**
   The design drops it silently on the receiving side; the sender needs an
   expiry.
5. **Directory sync is not triggered by a card change**; it runs on a timer or
   on demand.

---

## 12. Open decisions

1. Whether a hub may be both a personal hub and a directory, or a directory is
   always its own install. The design allows both.
2. Which sign-in a public directory requires first: email, domain proof or
   invite.
3. Whether the `ask` grant may read Ticket history by default, or only history
   the owner marked shareable. The design says marked only.
4. The domain of the A2A extension URI.
