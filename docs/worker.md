# FeedbackKit Worker

One Worker, `featurekit` (`worker/src/featurekit.ts`, config `deploy/wrangler.template.jsonc`), keeps every app's
feedback. The app talks to its own backend (`/feedback`, [api.md](api.md)). That backend checks the sender, as it does
for every route, and forwards the request here with the app's name and the sender's GitHub login
([An app's backend](#an-apps-backend)).

## Who gets what

`APPS` names each app's repo and its people:

```json
{"prhub": {"repo": "jai/prhub", "owners": ["jai"], "builders": ["poom"], "issues": true}}
```

- **Owners**: a chat with a coding agent on the owner's Mac. It makes the change, tests it and ships a build.
- **Builders**: the same chat, but the agent opens a pull request for an owner to merge. It never pushes to main.
- **Everyone else**: with `issues`, a public issue on the repo ([Issues](#issues)); without it, `403`.
- **`"echo": true`**: a test app ([api.md](api.md#the-test-app)). The runner answers its owners' messages with an echo,
  never an agent; it never opens issues, whatever `issues` says; and deletion is immediate.

Each sender's chats are their own (`apps/<app>/users/<login>/` in R2). Logins compare without case.

## Routes

App Workers (bearer `CALLER_TOKEN`, headers `X-FeedbackKit-App` and `X-FeedbackKit-Login`): `GET/POST /feedback` and
`GET/POST /feedback/{id}`, `DELETE /feedback/{id}`, `GET /feedback?deleted=true` and `POST /feedback/{id}/restore`, with the bodies and answers of [api.md](api.md). A repeat `client_ref`
answers the chat its first send made.

Runner (`POST`, bearer `RUNNER_TOKEN`): [below](#the-runners-messages).

## Issues

- A new chat opens a public issue on the repo: the first line as the title, the words, the screenshots, and
  `From @<login> in PRHub (build <n>).` `ISSUES_TOKEN`'s account opens it. The chat answers with the issue's link.
- A reply in the app is a comment naming the sender. Comments others write on GitHub show in the chat as `agent`
  messages, `**@<login>:** <text>`.
- `GET /feedback` adds `notice`. `builderOnline` is always true and `isWorking` false.
- At most 10 new issues per sender in 24 hours (`429`); replies do not count.
- Screenshots are public at `GET /images/<32 hex>.jpg|png`, as the issue shows them.

## The runner's messages

Each poll's work item also carries `app`, `login`, `repo`, `role` (`owner` or `builder`) and `name`: how the sender's
app names them, from its `X-FeedbackKit-Name` header or `names` in `APPS` (`{"jai": "Jai"}`), else null. Claim, result and agent
bodies carry the item's `app` and `login`; a claim answers them back with `repo` and `role`. A test app's items carry
`echo: true`: the runner answers them itself ([api.md](api.md#the-test-app)).

| Route | Body | Answer |
|---|---|---|
| `/runner/cleanup` | `{app, chat, run?}`, `{pending: true, after?}` or `{app, chat, ack}` | Run eligibility, pending purge requests or an acknowledgement |
| `/runner/poll` | `{orca, detail?}`: whether the agents' Mac answers, and why not | `{work: [{chat, message, first, at}]}`, oldest first |
| `/runner/claim` | `{chat, message}` | `{ok, text, build, first, title, images, videos}`; `409` not pending; `404` |
| `/runner/media` | `{chat, message, index}` | the message's `index`th attachment, its bytes with their `Content-Type`; `404` |
| `/runner/result` | `{chat, message, status: "delivered" \| "failed", detail?}` | `{ok}`; `409` not claimed |
| `/runner/agent` | `{chat, messages: [{id, text, at}], isWorking, activity, thread, shipped?, ended?, asks?, title?, summary?, title_intent?}` | `{ok, title, title_set_by}`: the chat's name as it stands; `404` no chat; `400` a bad side |
| `/runner/wait` | `{since, ms}`: the wake count the runner last saw, and how long to hold (at most 25,000) | `{seq}`; `404` no long poll |

- A message is `pending` → `delivering` (claim) → `delivered` or `failed` (result). A claim is one conditional
  `UPDATE`, so it succeeds once per lease. A claim with no result in 5 minutes (its answer was lost, or the runner
  restarted) has lost its lease: polls offer the message again and a new claim takes it. The runner keeps each message
  once by its id, so a message it had queued is not queued again; it sends the result again. One left `delivering` for
  15 minutes shows as failed and is never offered again.
- `wait` is the runner's long poll. Each owner's or builder's message sent adds one to a count (the `RUNNER_WAKE`
  Durable Object, `worker/src/runner-wake.ts`). A `since` that is not the count, or none, answers at once; otherwise the
  answer comes at the next message or after `ms`. The runner then polls, so a message is claimed in about a second. The
  count restarts at another number when the object does, which wakes the runner once for nothing.
- `agent` replaces the agent's side of the chat: all its messages so far (at most 500, 20,000 characters each), and
  `shipped` ([api.md](api.md#shipped), `worker/src/shipped.ts`): kept with the side, `null` when absent. A `shipped` that
  is not as described refuses the whole side. `ended: true` says a reply can't reach the agent any more; the app then
  shows the chat read-only. `asks: true` says the agent's last word is a question for the sender (rex-runner's
  `reply --ask`): the row needs them until they send a message, even while `isWorking`. Each post says it anew, so a
  post without `asks` takes the question back.
- `title` names the chat; `activity` is the line under the name that says what the agent is working on now, and
  changes freely. See [Titles](#titles).
- A claim's `images` are the message's screenshots inline (`{media_type, data}`); its `videos`
  (`[{index, media_type, size, duration_ms}]`) are only named, and `media` fetches each one's bytes.
- Storage ([below](#storage)): a message is in D1 before its send answers.

## Titles

A chat's title is what it is about, set once, so the sender can find the chat again. What the agent is doing now goes
in `activity`, the "Working on" line under the title. `chats.title_set_by` says who set the title: `unset` (only the
first message's summary), `agent` or `user` (the sender). `worker/src/title-owner.ts` holds the whole transition table,
and each write goes through it:

| Title set by | Agent's `title` (`reply --title`) | `title_intent: "rename"` (`--rename`) | `"rename_by_user_request"` (`--rename-by-user-request`) | Sender's rename (`PATCH /feedback/{id}`) |
|---|---|---|---|---|
| `unset` | taken, now `agent` | taken, now `agent` | taken, now `user` | taken, now `user` |
| `agent` | ignored | taken | taken, now `user` | taken, now `user` |
| `user` | ignored | ignored | taken | taken |

- The sender's own name always wins. An agent may rename over it only when the sender asked for that, and the name it
  sets is then the sender's.
- A refused title changes nothing, so the chat does not move on. The answer says the name that was kept, and
  `reply` prints it.
- The coordinator's chat is `agent` from the start. Migration `0011_title_owner.sql` counts every chat made before it
  as set (`agent`).

## Storage

Migration 0013 adds `deleted_at` (epoch milliseconds), `deleted_by` (login), `purge_started_at` and the `active_chats` view.
The hourly cron purges up to 50 chats whose 30-day undo window has expired or whose purge was interrupted.
An app owner can also purge a specific deletion from Recently deleted. Both paths mark the chat before deleting R2
objects, blocking late restores. They remove rows last so retries retain the keys. Issue screenshots uploaded before
key tracking have no stored chat association and cannot be identified by either path.

Migration 0014 adds an empty `runner_cleanup` table. The same transaction that purges an agent chat records its app,
chat ID and deletion time. Test-app deletes and issue chats create no request.
The runner bearer can read up to 50 outstanding requests in chat ID order and pass the last ID as `after`.
The runner sends the deletion time as `ack` only after verifying all matching runs. Repeating that acknowledgement
is safe. A different deletion time or a recreated chat returns 409. An unknown chat never authorizes removal.

FeedbackKit's Worker is the one durable store. D1 (`feedbackkit`, binding `DB`, schema in
[worker/migrations](../worker/migrations)) holds every chat, message, delivery state, agent side and coding thread;
R2 (`featurekit`, binding `FEEDBACK`) holds the screenshots, each message's under
`apps/<app>/users/<login>/feedback/chats/<chat>/img/<message>/<n>.json` and an issue's public ones under `images/`.
A video's bytes are raw under `apps/<app>/users/<login>/feedback/uploads/<upload>`, from its `PUT`
([api.md](api.md#videos)); D1's `uploads` says whose it is and which message took it.

- A send writes its screenshots to R2, then its chat and message to D1 in one transaction, then answers: a message
  the app has an answer for is kept (one checkmark). `delivered` from the runner is the second.
- A send's `client_ref` goes on its message in that same transaction, and a UNIQUE index on `(chat, client_ref)`
  refuses a second one; a new chat's id comes from the sender and the ref, so its primary key does the same. A retry
  answers the first send's chat, even when the first try failed after its insert.
- A claim is one `UPDATE … WHERE status = 'pending'` (or `delivering` with its lease run out), so it succeeds once per
  lease.
- Before 2026-11-15 the chats lived in R2 as JSON under each sender's prefix. `POST /admin/migrate` (bearer
  `ADMIN_TOKEN`, [migrate.ts](../worker/src/migrate.ts)) copies them into D1 and answers counts per sender, R2 against
  D1. It can run again: a message's status only moves forward and an agent side only replaces an older one. R2 is
  only read by the importer. The purge removes legacy per-chat messages and agent data to prevent re-import.
  `feedback/threads.json` (the Managed Agents sessions before FeedbackKit) is not
  moved.

## An app's backend

An app never calls this Worker itself. Its own backend (a Worker, the Trips Go API, anything with HTTPS) signs the
person in, then forwards `GET/POST /feedback` and `/feedback/{id}` here with:

- `Authorization: Bearer <CALLER_TOKEN>`: one secret per FeedbackKit deployment, kept by the backend (PRHub's Worker
  calls it `FEEDBACKKIT_TOKEN`).
- `X-FeedbackKit-App`: the app's key in `APPS`.
- `X-FeedbackKit-Login`: the signed-in person's GitHub login. The backend vouches for it; FeedbackKit trusts it.

It passes the body and the answer through unchanged. An answer that is not JSON reaches the app as `502`, never as a
`404`.

A backend that is a Worker on FeedbackKit's own Cloudflare account reaches it by a service binding: Cloudflare refuses
its fetch of a same-account `workers.dev` URL. Anything else uses the Worker's `https` URL. FeedbackKit links issue
screenshots to its `PUBLIC_URL`, since a request through a binding names no public host.

PRHub's Worker is the reference backend: `FEEDBACKKIT_APP` (a var), `FEEDBACKKIT_TOKEN` (a secret) and a `FEEDBACKKIT`
binding or `FEEDBACKKIT_URL` ([jai/prhub `docs/api.md`](https://github.com/jai/prhub/blob/main/docs/api.md#feedback)).

## Deploy

Each `vX.Y.Z` GitHub Release deploys the Worker through `.github/workflows/deploy-kit.yml`, which runs
`deploy/deploy.sh` on the tag (`gh workflow run deploy-kit.yml -f tag=vX.Y.Z` deploys a tag again). Its secrets are
`FEEDBACKKIT_CLOUDFLARE_API_TOKEN` (Workers Scripts and D1, edit) and `FEEDBACKKIT_CLOUDFLARE_ACCOUNT_ID`. By hand, only
in an emergency: `CLOUDFLARE_API_TOKEN=… CLOUDFLARE_ACCOUNT_ID=… deploy/deploy.sh` from the repo root, on a committed
HEAD. It renders
`deploy/wrangler.jsonc` (gitignored) from the template, with the `feedbackkit` D1 database's id; runs the Worker's
tests; applies D1's migrations and **stops unless D1 then lists none still to apply**; and only then deploys, named for
the commit. Code that needs a column the database lacks fails every request that touches it (2026-11-15: migration
0004 failed D1's foreign-key check, and the Worker went out before anyone saw; the script exists so it cannot again).

Secrets are set once, with `wrangler secret put --config deploy/wrangler.jsonc` from `worker/`: `CALLER_TOKEN` (the
backends'), `RUNNER_TOKEN` (the runner's), `ISSUES_TOKEN` (opens issues), `ADMIN_TOKEN` (the migration and the APNs
check), `APP_KEYS` (FeedbackKit tokens), `APNS_KEY_ID`, `APNS_TEAM_ID`, `APNS_KEY_P8` (pushes) and `ACP_SECRET` (live).
A new app is one entry in `APPS` and a deploy.

The live protocol's server is `@jai/agentchat-live`, vendored as `worker/vendor/jai-agentchat-live-a42e23c.tgz`: built
from [jai/agentchatkit](https://github.com/jai/agentchatkit) `server/` at a42e23c (`npm ci && npm run build && npm
pack`), because no release carries it yet. TODO: agentchatkit cannot tag a release until its release job may create
tags over commits that change workflow files (a credential from Jai, with the github-infrastructure session). Once it
tags, depend on the release's tarball URL in `worker/package.json` and delete `worker/vendor/`. Its conformance suite runs in `worker/test/acp.test.ts`. Deploying it needs the secret `ACP_SECRET` (signs ACP
connection ids; any long random string) and D1 migration 0004.
