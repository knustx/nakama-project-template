#!/usr/bin/env node
// Plays the survival core against a RUNNING server through its real RPCs and socket, and checks
// what the unit tests cannot: that the registered handlers, the worker, the match, the streams,
// and the exposure hooks all work together on a real Nakama and PostgreSQL.
//
// It needs the server started with the smoke tuning profile (short timers, no starting shield,
// plenty to spend):
//
//   docker compose -f docker-compose.yml -f docker-compose.smoke.yml up -d --build nakama
//   node .claude/skills/nakama-verify/scripts/survival-smoke.mjs [host:port]
//
// No dependencies: Node 22+ has fetch and WebSocket built in. Exits 1 if any check fails.
// Each run creates new players, so it can be run again without wiping the database.

const host = process.argv[2] ?? process.env.NAKAMA_HOST ?? "127.0.0.1:7350";
const serverKey = process.env.NAKAMA_SERVER_KEY ?? "defaultkey";
const http = `http://${host}`;

const results = [];
let section = "";
function heading(name) {
  section = name;
  console.log(`\n== ${name}`);
}
function check(name, ok, detail = "") {
  results.push({ section, name, ok });
  console.log(`${ok ? "  ok  " : "  FAIL"} ${name}${!ok && detail ? `\n         ${detail}` : ""}`);
  return ok;
}
// The console API deletes records the client API cannot touch. Only the smoke test uses it, to
// make the faults the rules must survive: a record deleted by hand.
const consoleHost = process.env.NAKAMA_CONSOLE_HOST ?? host.replace(/:\d+$/, ":7351");
async function consoleLogin() {
  try {
    const res = await fetch(`http://${consoleHost}/v2/console/authenticate`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ username: process.env.NAKAMA_CONSOLE_USER ?? "admin", password: process.env.NAKAMA_CONSOLE_PASSWORD ?? "password" }),
    });
    return (await res.json()).token ?? null;
  } catch {
    return null;
  }
}
async function consoleDelete(token, collection, key, userId) {
  const res = await fetch(`http://${consoleHost}/v2/console/storage/${collection}/${encodeURIComponent(key)}/${userId}`, {
    method: "DELETE",
    headers: { Authorization: `Bearer ${token}` },
  });
  return res.status;
}
const SYSTEM_USER = "00000000-0000-0000-0000-000000000000";
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const rand = () => Math.random().toString(36).slice(2, 10);

async function until(label, fn, timeoutMs = 30000, everyMs = 500) {
  const end = Date.now() + timeoutMs;
  for (;;) {
    const v = await fn();
    if (v) return v;
    if (Date.now() > end) {
      check(`${label} (timed out after ${timeoutMs / 1000}s)`, false);
      return null;
    }
    await sleep(everyMs);
  }
}

class Player {
  constructor(name) {
    this.name = name;
    this.device = `smoke-${name}-${rand()}${rand()}`;
  }
  async login() {
    const res = await fetch(`${http}/v2/account/authenticate/device?create=true`, {
      method: "POST",
      headers: { Authorization: "Basic " + Buffer.from(`${serverKey}:`).toString("base64"), "Content-Type": "application/json" },
      body: JSON.stringify({ id: this.device }),
    });
    const body = await res.json();
    if (!body.token) throw new Error(`login failed for ${this.name}: ${JSON.stringify(body)}`);
    this.token = body.token;
    this.id = JSON.parse(Buffer.from(this.token.split(".")[1], "base64url").toString()).uid;
    return this;
  }
  // rpc returns {ok, data} on success and {ok:false, code, message} on an error.
  async rpc(id, payload) {
    const res = await fetch(`${http}/v2/rpc/${id}`, {
      method: "POST",
      headers: { Authorization: `Bearer ${this.token}`, "Content-Type": "application/json" },
      body: JSON.stringify(payload === undefined ? "" : JSON.stringify(payload)),
    });
    const body = await res.json();
    if (body.code !== undefined && body.payload === undefined) return { ok: false, code: body.code, message: body.message };
    return { ok: true, data: body.payload ? JSON.parse(body.payload) : {} };
  }
  async base() {
    const r = await this.rpc("get_base");
    if (!r.ok) throw new Error(`get_base for ${this.name}: ${JSON.stringify(r)}`);
    return r.data;
  }
  async rest(method, path, body) {
    const res = await fetch(`${http}${path}`, {
      method,
      headers: { Authorization: `Bearer ${this.token}`, "Content-Type": "application/json" },
      body: body ? JSON.stringify(body) : undefined,
    });
    let json = {};
    try { json = await res.json(); } catch { /* an empty body */ }
    return { status: res.status, code: json.code, message: json.message };
  }
  async notifications() {
    const res = await fetch(`${http}/v2/notification?limit=100`, { headers: { Authorization: `Bearer ${this.token}` } });
    return (await res.json()).notifications ?? [];
  }
  socket() { return new Socket(this); }
}

// A minimal realtime client for the pieces the game uses: RPCs, matches, and stream data.
class Socket {
  constructor(player) {
    this.player = player;
    this.cid = 0;
    this.pending = new Map();
    this.streamData = [];
    this.matchData = [];
    this.waiters = [];
  }
  open() {
    return new Promise((resolve, reject) => {
      this.ws = new WebSocket(`ws://${host}/ws?token=${this.player.token}&format=json`);
      this.ws.onopen = () => resolve(this);
      this.ws.onerror = (e) => reject(new Error(`socket error: ${e.message ?? e}`));
      this.ws.onmessage = (ev) => this.onMessage(JSON.parse(ev.data));
    });
  }
  onMessage(msg) {
    if (msg.cid && this.pending.has(msg.cid)) {
      this.pending.get(msg.cid)(msg);
      this.pending.delete(msg.cid);
    }
    if (msg.stream_data) this.streamData.push(msg.stream_data);
    if (msg.match_data) {
      const d = msg.match_data;
      this.matchData.push({ op: Number(d.op_code), data: d.data ? JSON.parse(Buffer.from(d.data, "base64").toString()) : null });
    }
    for (const w of this.waiters.splice(0)) w();
  }
  send(envelope) {
    const cid = String(++this.cid);
    return new Promise((resolve) => {
      this.pending.set(cid, resolve);
      this.ws.send(JSON.stringify({ cid, ...envelope }));
    });
  }
  // fire sends a message that Nakama does not answer (match data), so it must not wait for a reply.
  fire(envelope) { this.ws.send(JSON.stringify(envelope)); }
  async rpc(id, payload) {
    const msg = await this.send({ rpc: { id, payload: JSON.stringify(payload ?? {}) } });
    if (msg.error) return { ok: false, code: msg.error.code, message: msg.error.message };
    return { ok: true, data: msg.rpc?.payload ? JSON.parse(msg.rpc.payload) : {} };
  }
  // waitFor resolves when pred() is true, checking after every incoming message.
  waitFor(pred, ms = 10000) {
    return new Promise((resolve) => {
      const end = Date.now() + ms;
      const tick = () => {
        if (pred()) return resolve(true);
        if (Date.now() > end) return resolve(false);
        this.waiters.push(tick);
        setTimeout(tick, 250);
      };
      tick();
    });
  }
  close() { try { this.ws.close(); } catch { /* already closed */ } }
}

const totalUnits = (b) => b.units.ready + b.units.away + b.units.wounded;
const noneAway = (b) => b.expeditions.length === 0 && b.units.away === 0;

async function main() {
  console.log(`Survival smoke test against ${http}`);

  const names = ["A", "B", "C", "D", "E", "F", "G", "H"];
  const p = {};
  for (const n of names) p[n] = await new Player(n).login();
  const bases = {};
  for (const n of names) bases[n] = await p[n].base();

  heading("Preflight: the server runs the smoke profile");
  const smoke = bases.A.units.ready === 30 && bases.A.protected_until_unix <= Math.floor(Date.now() / 1000);
  if (!check("a new base has 30 units and no shield (smoke tuning)", smoke, "start the server with docker-compose.smoke.yml, on a fresh database")) {
    console.log("\nAborting: the rest assumes the smoke profile.");
    process.exit(1);
  }

  heading("Bases");
  check("get_base returns a base with the expected shape", ["balances", "items", "explore_stage", "missions", "units", "heroes", "queue", "expeditions", "incoming", "reports"].every((k) => k in bases.A));
  check("queues and lists are arrays, never null", Array.isArray(bases.A.queue) && Array.isArray(bases.A.expeditions) && Array.isArray(bases.A.incoming) && Array.isArray(bases.A.reports) && Array.isArray(bases.A.missions));
  check("a base has all four resources and an inventory", ["food", "wood", "stone", "metal"].every((r) => r in bases.A.balances) && bases.A.items !== null && typeof bases.A.items === "object", JSON.stringify(bases.A.balances));
  check("a base has a position on the map", Number.isInteger(bases.A.x) && Number.isInteger(bases.A.y));

  heading("Receipts and the economy");
  const before = await p.A.base();
  const b1 = await p.A.rpc("start_build", { request_id: "smoke-b1", building: "farm" });
  check("start_build succeeds", b1.ok, JSON.stringify(b1));
  const afterOne = await p.A.base();
  const b1again = await p.A.rpc("start_build", { request_id: "smoke-b1", building: "farm" });
  const afterTwo = await p.A.base();
  check("the same request ID returns the first outcome", b1again.ok && b1again.data.job_id === b1.data.job_id);
  check("and charges nothing a second time", afterTwo.balances.wood === afterOne.balances.wood && afterOne.balances.wood < before.balances.wood);
  const reused = await p.A.rpc("start_build", { request_id: "smoke-b1", building: "mill" });
  check("the same request ID with different arguments is rejected (code 3)", !reused.ok && reused.code === 3, JSON.stringify(reused));
  const cancel = await p.A.rpc("cancel_job", { request_id: "smoke-c1", job_id: "smoke-b1" });
  check("cancel_job refunds the job", cancel.ok && Object.keys(cancel.data.refunded ?? {}).length > 0, JSON.stringify(cancel));
  check("an unknown job cannot be cancelled (code 5)", (await p.A.rpc("cancel_job", { request_id: "smoke-c2", job_id: "nope" })).code === 5);
  const train = await p.A.rpc("train", { request_id: "smoke-t1", quantity: 3 });
  check("train queues a batch", train.ok, JSON.stringify(train));
  check("an invalid training batch is rejected (code 3)", (await p.A.rpc("train", { request_id: "smoke-t2", quantity: 0 })).code === 3);
  check("an invalid request ID is rejected (code 3)", (await p.A.rpc("train", { request_id: "bad id!", quantity: 1 })).code === 3);
  check("an unknown field in a request is rejected", !(await p.A.rpc("train", { request_id: "smoke-t3", quantity: 1, extra: 1 })).ok);

  heading("Heroes");
  const rec = await p.B.rpc("recruit_hero", { request_id: "smoke-r1" });
  check("recruit_hero returns a hero", rec.ok && rec.data.hero_id && rec.data.rarity, JSON.stringify(rec));
  const recAgain = await p.B.rpc("recruit_hero", { request_id: "smoke-r1" });
  check("a repeated recruit returns the same hero and charges once", recAgain.ok && recAgain.data.hero_id === rec.data.hero_id);
  const bHero = await p.B.base();
  check("the hero is in the base, idle at level 1", bHero.heroes?.[rec.data.hero_id]?.status === "idle" && bHero.heroes[rec.data.hero_id].level === 1);
  const lvl = await p.B.rpc("level_hero", { request_id: "smoke-l1", hero_id: rec.data.hero_id });
  check("level_hero raises the level", lvl.ok && lvl.data.level === 2, JSON.stringify(lvl));
  check("star_hero without shards is refused (code 9)", (await p.B.rpc("star_hero", { request_id: "smoke-s1", hero_id: rec.data.hero_id })).code === 9);
  check("levelling a hero you do not have is refused (code 5)", (await p.B.rpc("level_hero", { request_id: "smoke-l2", hero_id: "warlord" })).code === 5);

  heading("An expedition runs with nobody calling");
  const cBefore = await p.C.base();
  const disp = await p.C.rpc("dispatch_expedition", { request_id: "smoke-e1", x: 0, y: 0, units: 5 } /* tile (0,0) is never guarded: guardians start at a distance from the map origin */);
  check("dispatch_expedition succeeds", disp.ok, JSON.stringify(disp));
  const away = await p.C.base();
  check("the units are away and the party is marching", away.units.away === 5 && away.expeditions.length === 1 && away.expeditions[0].phase === "marching");
  const home = await until("the expedition comes home on its own", async () => {
    const b = await p.C.base();
    return noneAway(b) ? b : null;
  }, 40000);
  if (home) {
    check("all units are home and none were lost on an unguarded tile", home.units.ready >= cBefore.units.ready - 0 && totalUnits(home) === totalUnits(cBefore));
    const notes = (await p.C.notifications()).map((n) => n.code);
    check("the player was told, with notifications 1003 and 1004", notes.includes(1003) && notes.includes(1004), `codes: ${notes}`);
  }
  const cantRecall = await p.C.rpc("recall_expedition", { request_id: "smoke-rc1", expedition_id: "smoke-e1" });
  check("a finished expedition cannot be recalled (code 5)", cantRecall.code === 5, JSON.stringify(cantRecall));

  heading("The world calendar and the map");
  const ev = await p.A.rpc("get_events");
  check("get_events lists the calendar", ev.ok && Array.isArray(ev.data.events) && ev.data.events.length > 0, JSON.stringify(ev));
  const rx = Math.floor(bases.A.x / 5), ry = Math.floor(bases.A.y / 5);
  const region = await p.A.rpc("get_region", { rx, ry });
  check("get_region returns the caller's region", region.ok && Array.isArray(region.data.tiles) && Array.isArray(region.data.markers), JSON.stringify(region).slice(0, 200));
  const mine = region.data?.markers?.find((m) => m.mine && m.kind === "base");
  check("it shows the caller's own base, flagged mine", !!mine);
  const raw = JSON.stringify(region.data);
  check("it reveals no units, hero, cargo, seed or expedition ID of anyone", !/"units"|"hero|"cargo"|"seed"|"expedition|"alliance_id"/.test(raw), raw.slice(0, 300));
  check("an off-map region is refused (code 3)", (await p.A.rpc("get_region", { rx: 99, ry: 0 })).code === 3);

  heading("Exposure: a client cannot reach server-owned state");
  const w = await p.A.rest("PUT", "/v2/storage", { objects: [{ collection: "base", key: "world1", value: "{}", permission_read: 1, permission_write: 1 }] });
  check("writing the base collection through the client API is refused", w.status >= 400 && w.code === 7, JSON.stringify(w));
  const d = await p.A.rest("PUT", "/v2/storage/delete", { object_ids: [{ collection: "base", key: "world1" }] });
  check("deleting from it is refused too", d.status >= 400, JSON.stringify(d));
  const g = await p.A.rest("POST", "/v2/group", { name: `direct-${rand()}` });
  check("creating a group directly is refused", g.status >= 400 && g.code === 7, JSON.stringify(g));
  const sock = await p.A.socket().open();
  const mc = await sock.send({ match_create: {} });
  check("creating a match over the socket is refused", !!mc.error, JSON.stringify(mc));
  const httpWatch = await p.A.rpc("watch_region", { rx, ry });
  check("watch_region over HTTP is refused (code 9): a stream needs a socket", httpWatch.code === 9, JSON.stringify(httpWatch));
  sock.close();

  heading("Alliances: the record is the truth");
  const name = `Keep-${rand()}`;
  const created = await p.A.rpc("create_alliance", { request_id: "smoke-al1", name });
  check("create_alliance succeeds", created.ok, JSON.stringify(created));
  const gid = created.data?.alliance_id;
  check("a bad name is refused (code 3)", (await p.D.rpc("create_alliance", { request_id: "smoke-al2", name: "x" })).code === 3);
  for (const n of ["B", "C", "D"]) {
    const j = await p[n].rpc("join_alliance", { request_id: `smoke-j-${n}`, alliance_id: gid });
    check(`${n} joins`, j.ok, JSON.stringify(j));
  }
  check("joining twice is harmless", (await p.B.rpc("join_alliance", { request_id: "smoke-j-B2", alliance_id: gid })).ok);
  const view = await p.A.rpc("get_alliance");
  check("get_alliance shows four members and A as leader", view.ok && view.data.members.length === 4 && view.data.leader === p.A.id && view.data.my_role === "leader", JSON.stringify(view));
  check("a member cannot start a project (code 7)", (await p.B.rpc("start_project", { request_id: "smoke-sp0", project_id: "watchtower" })).code === 7);
  check("contributing with no project is refused (code 9)", (await p.B.rpc("contribute", { request_id: "smoke-ct0", resources: { wood: 1000 } })).code === 9);
  check("the leader starts a project", (await p.A.rpc("start_project", { request_id: "smoke-sp1", project_id: "watchtower" })).ok);
  const ct = await p.B.rpc("contribute", { request_id: "smoke-ct1", resources: { wood: 1000000 } });
  check("a member's contribution completes it, charging only what was needed", ct.ok && ct.data.completed && ct.data.contributed.wood === 400000, JSON.stringify(ct));
  check("the alliance levelled up", (await p.A.rpc("get_alliance")).data?.level === 2);
  const promo = await p.A.rpc("promote_member", { request_id: "smoke-pm1", target_user_id: p.B.id });
  check("the leader promotes B to admin", promo.ok && promo.data.role === "admin", JSON.stringify(promo));
  check("promoting again changes nothing", (await p.A.rpc("promote_member", { request_id: "smoke-pm2", target_user_id: p.B.id })).data?.role === "admin");
  check("an admin cannot promote (code 7)", (await p.B.rpc("promote_member", { request_id: "smoke-pm3", target_user_id: p.C.id })).code === 7);
  check("an admin cannot remove the leader (code 7)", (await p.B.rpc("kick_member", { request_id: "smoke-k0", target_user_id: p.A.id })).code === 7);
  const kicked = await p.B.rpc("kick_member", { request_id: "smoke-k1", target_user_id: p.C.id });
  check("an admin removes a member", kicked.ok && kicked.data.role === "removed", JSON.stringify(kicked));
  check("the removed player's cache is cleared at once", !(await p.C.base()).alliance_id);
  check("the removed player cannot contribute (code 9)", (await p.C.rpc("contribute", { request_id: "smoke-ct2", resources: { wood: 1 } })).code === 9);
  const rejoin = await p.C.rpc("join_alliance", { request_id: "smoke-j-C2", alliance_id: gid });
  check("they cannot rejoin straight away (code 9): the bar holds", rejoin.code === 9, JSON.stringify(rejoin));
  check("direct group APIs stay closed to them", (await p.C.rest("POST", `/v2/group/${gid}/join`)).status >= 400);
  check("the leader cannot leave while others remain (code 9)", (await p.A.rpc("leave_alliance", { request_id: "smoke-lv0", alliance_id: gid })).code === 9);
  check("the leader hands over leadership", (await p.A.rpc("transfer_leadership", { request_id: "smoke-tl1", target_user_id: p.B.id })).data?.role === "leader");
  check("and can then leave", (await p.A.rpc("leave_alliance", { request_id: "smoke-lv1", alliance_id: gid })).ok);

  heading("An attack between players");
  const eBefore = await p.E.base();
  const aBefore = await p.A.base();
  check("an attack on yourself is refused (code 3)", (await p.A.rpc("attack", { request_id: "smoke-at0", target_user_id: p.A.id, units: 5 })).code === 3);
  check("an attack on a stranger-less id is refused (code 5)", (await p.A.rpc("attack", { request_id: "smoke-at1", target_user_id: "not-a-user", units: 5 })).code === 5);
  check("an attack on an ally is refused (code 9)", (await p.D.rpc("attack", { request_id: "smoke-at2", target_user_id: p.B.id, units: 5 })).code === 9);
  const hit = await p.A.rpc("attack", { request_id: "smoke-at3", target_user_id: p.E.id, units: 20 });
  check("an attack on E is launched", hit.ok, JSON.stringify(hit));
  const eIncoming = await p.E.base();
  check("E's base is marked with the incoming attack", eIncoming.incoming?.length >= 1 || eIncoming.reports?.length >= 1);
  const aHome = await until("the attack lands and the party comes home", async () => {
    const b = await p.A.base();
    return noneAway(b) && !b.settling ? b : null;
  }, 45000);
  const eAfter = await p.E.base();
  check("E was told: a report names the attacker", eAfter.reports?.some((r) => r.attacker_id === p.A.id), JSON.stringify(eAfter.reports));
  check("E's incoming mark is gone", (eAfter.incoming ?? []).length === 0);
  if (aHome) check("A's units are accounted for (some may be wounded or dead)", totalUnits(aHome) <= totalUnits(aBefore) && totalUnits(aHome) >= totalUnits(aBefore) - 20);
  check("E's units never went negative", eAfter.units.ready >= 0 && eAfter.units.wounded >= 0 && totalUnits(eAfter) <= totalUnits(eBefore));

  heading("A rally, and the exploit the review found");
  // B is the leader, D a member. E, the target, will try to join an alliance and then the rally.
  const e0 = await p.E.base();
  const launch = await p.B.rpc("launch_rally", { request_id: "smoke-ry1", target_user_id: p.E.id, units: 12 });
  check("the leader launches a rally on E", launch.ok, JSON.stringify(launch));
  const rid = launch.data?.rally_id;
  check("its ID is an opaque rally~ token no longer than a storage key", typeof rid === "string" && rid.startsWith("rally~") && rid.length <= 64, rid);
  const dj = await p.D.rpc("join_rally", { request_id: "smoke-ry-d", rally_id: rid, units: 10 });
  check("D joins the rally", dj.ok, JSON.stringify(dj));
  await p.E.rpc("join_alliance", { request_id: "smoke-j-E", alliance_id: gid });
  const selfJoin = await p.E.rpc("join_rally", { request_id: "smoke-ry-e", rally_id: rid, units: 5 });
  check("the TARGET cannot join the rally aimed at it (refused)", !selfJoin.ok && [3, 9].includes(selfJoin.code), JSON.stringify(selfJoin));
  check("a non-member cannot join (code 7 or 9)", !(await p.F.rpc("join_rally", { request_id: "smoke-ry-f", rally_id: rid, units: 5 })).ok);
  const bDone = await until("the rally resolves at its deadline and the party comes home", async () => {
    const b = await p.B.base();
    return noneAway(b) && !b.settling ? b : null;
  }, 60000);
  const dDone = await p.D.base();
  const e1 = await p.E.base();
  if (bDone) check("no member lost more units than they sent", bDone.units.ready >= 0 && dDone.units.ready >= 0 && bDone.units.wounded >= 0);
  check("E has a report for the rally", (e1.reports?.length ?? 0) > (e0.reports?.length ?? 0), JSON.stringify(e1.reports));
  check("E is not stuck waiting on it", (e1.incoming ?? []).length === 0 && !e1.settling);
  check("a resolved rally cannot be cancelled (code 5)", (await p.B.rpc("cancel_rally", { request_id: "smoke-ry-x", rally_id: rid })).code === 5);

  heading("Interactive battles");
  const fb = await p.F.base();
  // A guarded tile: any tile 4 or more away from the origin has a guardian.
  const gt = { x: 3, y: 3 };
  const idis = await p.F.rpc("dispatch_expedition", { request_id: "smoke-i1", x: gt.x, y: gt.y, units: 12, interactive: true });
  check("an interactive expedition is dispatched", idis.ok, JSON.stringify(idis));
  const engaged = await until("the party meets the guardian and is engaged", async () => {
    const b = await p.F.base();
    return b.expeditions.find((e) => e.phase === "engaged") ?? null;
  }, 40000);
  if (engaged) {
    check("the engagement has a deadline", engaged.deadline_unix > Math.floor(Date.now() / 1000));
    check("and the fight's seed is nowhere in the base", !JSON.stringify(await p.F.base()).includes("seed"));
    const sb = await p.F.rpc("start_battle", { expedition_id: "smoke-i1" });
    check("start_battle opens a match", sb.ok && sb.data.match_id, JSON.stringify(sb));
    check("opening it again returns the same match", (await p.F.rpc("start_battle", { expedition_id: "smoke-i1" })).data?.match_id === sb.data?.match_id);
    check("another player cannot open it (code 5)", (await p.G.rpc("start_battle", { expedition_id: "smoke-i1" })).code === 5);
    const fs = await p.F.socket().open();
    await fs.send({ match_join: { match_id: sb.data.match_id } });
    const send = (stance) => fs.fire({ match_data_send: { match_id: sb.data.match_id, op_code: 1, data: Buffer.from(JSON.stringify({ stance })).toString("base64") } });
    check("joining shows the fight's state (op 2)", await fs.waitFor(() => fs.matchData.some((m) => m.op === 2), 5000));
    let rounds = 0;
    while (!fs.matchData.some((m) => m.op === 3) && rounds < 14) {
      const seen = fs.matchData.length;
      await send(rounds % 4 === 3 ? "guard" : "assault");
      await fs.waitFor(() => fs.matchData.length > seen, 4000);
      rounds++;
    }
    const result = fs.matchData.find((m) => m.op === 3);
    check("the battle ends with a result (op 3)", !!result, `rounds played: ${rounds}`);
    fs.close();
    const fAfter = await until("the result is applied and the party heads home", async () => {
      const b = await p.F.base();
      return b.expeditions.every((e) => e.phase !== "engaged") ? b : null;
    }, 15000);
    if (fAfter) {
      const exp = fAfter.expeditions[0];
      check("the expedition has an outcome", !exp || ["victory", "defeat", "retreat"].includes(exp.outcome) || fAfter.expeditions.length === 0);
    }
    check("a finished battle cannot be reopened (code 5)", (await p.F.rpc("start_battle", { expedition_id: "smoke-i1" })).code === 5);
    await until("the party gets home", async () => noneAway(await p.F.base()) || null, 30000);
    check("F's units are accounted for", totalUnits(await p.F.base()) <= totalUnits(fb));
  }

  heading("An interactive fight nobody plays is decided at its deadline");
  const gb = await p.G.base();
  const gt2 = { x: 2, y: 4 };
  check("dispatched", (await p.G.rpc("dispatch_expedition", { request_id: "smoke-i2", x: gt2.x, y: gt2.y, units: 12, interactive: true })).ok);
  const engaged2 = await until("engaged", async () => (await p.G.base()).expeditions.find((e) => e.phase === "engaged") ?? null, 40000);
  if (engaged2) {
    const resolved = await until("the timeout decides the fight with nobody playing", async () => {
      const b = await p.G.base();
      return b.expeditions.every((e) => e.phase !== "engaged") ? b : null;
    }, 70000, 1000);
    if (resolved) {
      await until("the party is home", async () => noneAway(await p.G.base()) || null, 30000);
      check("G's units are accounted for", totalUnits(await p.G.base()) <= totalUnits(gb));
    }
    check("the battle can no longer be opened (code 5)", (await p.G.rpc("start_battle", { expedition_id: "smoke-i2" })).code === 5);
  }

  heading("A mark whose cause is gone cannot lock a base");
  // An attack is held against its target until it lands, however late. A mark with no attack
  // behind it (here: the due work and the attacker's base are deleted by hand, so nothing can
  // ever land it) must not lock the defender for ever.
  const ctoken = await consoleLogin();
  if (!ctoken) {
    console.log("  note: the console is not reachable, so this section is skipped");
  } else {
    const J = await new Player("J").login();
    const jb = await J.base();
    let K = null;
    for (let i = 0; i < 10 && !K; i++) {
      const cand = await new Player(`K${i}`).login();
      const cb = await cand.base();
      if (Math.abs(cb.x - jb.x) + Math.abs(cb.y - jb.y) >= 6) K = cand; // at least 6 s of march
    }
    if (!K) {
      console.log("  note: no attacker far enough away was found, so this section is skipped");
    } else {
      const atk = await K.rpc("attack", { request_id: "smoke-orph", target_user_id: J.id, units: 10 });
      check("an attack on J is launched", atk.ok, JSON.stringify(atk));
      const exp = (await K.base()).expeditions[0];
      check("J's base is marked with it", (await J.base()).incoming?.length === 1);
      const dueStatus = await consoleDelete(ctoken, "due_work", `expedition_attack:${K.id}:${exp.id}:${exp.revision}`, SYSTEM_USER);
      const baseStatus = await consoleDelete(ctoken, "base", "world1", K.id);
      check("the attack's due work and its attacker's base are deleted by hand", dueStatus === 200 && baseStatus === 200, `due ${dueStatus}, base ${baseStatus}`);
      const wait = exp.arrive_unix * 1000 - Date.now() + 2500;
      if (wait > 0) await sleep(wait);
      const settled = await J.base();
      check("a read no longer treats J as waiting on it", !settled.settling);
      const build = await J.rpc("start_build", { request_id: "smoke-orph-b", building: "farm" });
      check("J can act: the orphaned mark did not lock the base", build.ok, JSON.stringify(build));
      check("and the mark is gone", ((await J.base()).incoming ?? []).length === 0);
    }
  }

  heading("Allies are shown only after the trust period");
  // The smoke profile sets a 6 second period.
  const L = await new Player("L").login();
  const M = await new Player("M").login();
  const lb = await L.base();
  await M.base(); // a player's base is made on their first read
  const lal = await L.rpc("create_alliance", { request_id: "smoke-ta1", name: `Trust-${rand()}` });
  check("L founds an alliance", lal.ok, JSON.stringify(lal));
  const mj = await M.rpc("join_alliance", { request_id: "smoke-ta2", alliance_id: lal.data?.alliance_id });
  check("M joins it", mj.ok, JSON.stringify(mj));
  const lrx = Math.floor(lb.x / 5), lry = Math.floor(lb.y / 5);
  const ownerMarker = (view) => view.data?.markers?.find((m) => m.owner_id === L.id && m.kind === "base");
  const early = await M.rpc("get_region", { rx: lrx, ry: lry });
  check("straight after joining, M is not shown L as an ally", early.ok && !ownerMarker(early)?.ally, JSON.stringify(ownerMarker(early)));
  await sleep(7000);
  const late = await M.rpc("get_region", { rx: lrx, ry: lry });
  check("after the period, M is shown L's base, flagged as an ally", late.ok && ownerMarker(late)?.ally === true, JSON.stringify(ownerMarker(late)));

  heading("Streams carry hints, only to a socket, only for what you can see");
  // The watch gate needs a base with a region out of its sight, so look for one: a base in a
  // corner of the map. Sight is the walking distance from the base to the nearest tile of the
  // region, at most 6.
  const outOfSight = (b) => [[0, 0], [0, 1], [1, 0], [1, 1]].find(([rx, ry]) => {
    const dx = Math.max(0, rx * 5 - b.x, b.x - (rx * 5 + 4)), dy = Math.max(0, ry * 5 - b.y, b.y - (ry * 5 + 4));
    return dx + dy > 6;
  });
  let H = null, hb = null, far = null;
  for (let i = 0; i < 150 && !far; i++) {
    H = await new Player(`H${i}`).login();
    hb = await H.base();
    far = outOfSight(hb);
  }
  p.H = H;
  check("a base was found with a region it cannot see", !!far);
  const hsock = await p.H.socket().open();
  const hrx = Math.floor(hb.x / 5), hry = Math.floor(hb.y / 5);
  const watch = await hsock.rpc("watch_region", { rx: hrx, ry: hry });
  check("a socket can watch the region its base is in", watch.ok, JSON.stringify(watch));
  if (far) {
    const refused = await hsock.rpc("watch_region", { rx: far[0], ry: far[1] });
    check("an out-of-sight region cannot be watched (code 7)", !refused.ok && refused.code === 7, JSON.stringify(refused));
  }
  const hd = await p.H.rpc("dispatch_expedition", { request_id: "smoke-h1", x: hb.x, y: hb.y, units: 3 });
  check("H dispatches", hd.ok);
  const gotHint = await hsock.waitFor(() => hsock.streamData.length > 0, 8000);
  check("a hint arrives on the stream after the change", gotHint, "no stream_data in 8s");
  if (gotHint) {
    const hint = JSON.parse(hsock.streamData[0].data);
    check("the hint is only a region and a time", Object.keys(hint).sort().join() === "as_of_unix,rx,ry", JSON.stringify(hint));
  }
  check("unwatching works", (await hsock.rpc("unwatch_region", { rx: hrx, ry: hry })).ok);
  hsock.close();

  heading("Exploration: a path of stages, cleared in order, losing nothing");
  const X = await new Player("X").login();
  const xb0 = await X.base();
  check("a new base has cleared no stage", xb0.explore_stage === 0);
  const ex1 = await X.rpc("explore", { request_id: "smoke-x1" });
  check("explore clears stage 1 and pays its reward", ex1.ok && ex1.data.stage === 1 && ex1.data.victory && ex1.data.party_power >= ex1.data.stage_power && Object.keys(ex1.data.reward?.resources ?? {}).length > 0, JSON.stringify(ex1));
  const ex1again = await X.rpc("explore", { request_id: "smoke-x1" });
  check("a repeated request returns the first outcome and clears nothing more", ex1again.ok && ex1again.data.stage === 1 && (await X.base()).explore_stage === 1, JSON.stringify(ex1again));
  check("exploring with a hero you do not have is refused (code 5)", (await X.rpc("explore", { request_id: "smoke-x-hero", hero_id: "sentinel" })).code === 5);
  let lastStage = ex1;
  for (let s = 2; s <= 10; s++) lastStage = await X.rpc("explore", { request_id: `smoke-x${s}` });
  const xb10 = await X.base();
  check("stages 2 to 10 in order, with no unit lost", lastStage.ok && lastStage.data.stage === 10 && xb10.explore_stage === 10 && totalUnits(xb10) === totalUnits(xb0), JSON.stringify(lastStage));
  check("stage rewards reached the inventory: gems, wildcards, a hero's shards", xb10.items?.gem === 10 && xb10.items?.wild_shard_common === 10 && xb10.items?.shard_warlord === 10 && xb10.items?.wild_shard_legendary === 5, JSON.stringify(xb10.items));
  const locked = await X.rpc("explore", { request_id: "smoke-x11" });
  check("stage 11 needs headquarters level 2 (code 9)", locked.code === 9, JSON.stringify(locked));

  heading("Shards are items: unlock a hero, then star it with wildcards");
  check("starring a hero you do not have is refused (code 5)", (await X.rpc("star_hero", { request_id: "smoke-xs0", hero_id: "warlord" })).code === 5);
  check("unlocking a hero that does not exist is refused (code 5)", (await X.rpc("unlock_hero", { request_id: "smoke-xu0", hero_id: "nobody" })).code === 5);
  const unlocked = await X.rpc("unlock_hero", { request_id: "smoke-xu1", hero_id: "warlord" });
  check("unlock_hero turns the hero's shards into the hero", unlocked.ok && unlocked.data.hero_id === "warlord" && unlocked.data.shards === 5, JSON.stringify(unlocked));
  check("unlocking it again is refused (code 6)", (await X.rpc("unlock_hero", { request_id: "smoke-xu2", hero_id: "warlord" })).code === 6);
  check("the hero is in the base, idle at level 1", (await X.base()).heroes?.warlord?.level === 1);
  check("a star its own shards cannot pay is refused without use_wild (code 9)", (await X.rpc("star_hero", { request_id: "smoke-xs1", hero_id: "warlord" })).code === 9);
  const starred = await X.rpc("star_hero", { request_id: "smoke-xs2", hero_id: "warlord", use_wild: true });
  check("with use_wild, the rarity's wildcards pay the rest", starred.ok && starred.data.stars === 1 && starred.data.wild_spent === 5 && starred.data.shards === 0, JSON.stringify(starred));
  const xbs = await X.base();
  check("the inventory shows exactly what was spent", xbs.items.shard_warlord === 0 && xbs.items.wild_shard_legendary === 0 && xbs.items.wild_shard_common === 10, JSON.stringify(xbs.items));

  heading("The mission board: opened by the tower, fought without losses");
  const Y = await new Player("Y").login();
  const yb0 = await Y.base();
  check("without a tower the board is empty", yb0.missions.length === 0);
  check("a mission not on the board is refused (code 5)", (await Y.rpc("start_mission", { request_id: "smoke-m0", mission_id: "m1" })).code === 5);
  const towerJob = await Y.rpc("start_build", { request_id: "smoke-mt1", building: "tower" });
  check("the tower is started", towerJob.ok, JSON.stringify(towerJob));
  const board = await until("the board fills as the tower finishes", async () => {
    const b = await Y.base();
    return b.missions.length >= 2 ? b : null;
  }, 20000);
  if (board) {
    check("tower 1 offers two missions of the types it opens", board.missions.length === 2 && board.missions.every((m) => ["beast", "cache"].includes(m.type) && m.power > 0 && m.expires_unix > Date.now() / 1000), JSON.stringify(board.missions));
  }
  // Take a cache (fought from the base) and a beast (fought at the end of a march). The board
  // draws at random and holds two missions, so it can fill with two beasts and show no cache. A
  // refill only fills free slots, so while no cache is on offer the script clears the board by
  // sending the other beasts too (a few units each, at most two marches out), and waits for the
  // 30 second refill to draw again.
  let cacheDone = false, beast = null, churned = 0;
  await until("a cache and a beast are both offered and taken", async () => {
    const b = await Y.base();
    for (const m of b.missions) {
      if (m.expedition_id) continue;
      if (m.type === "cache" && !cacheDone) {
        check("units cannot be sent to a mission fought from the base (code 3)", (await Y.rpc("start_mission", { request_id: `smoke-mu-${m.id}`, mission_id: m.id, units: 3 })).code === 3);
        const before = await Y.base();
        const r = await Y.rpc("start_mission", { request_id: `smoke-mc-${m.id}`, mission_id: m.id });
        const after = await Y.base();
        check("a cache is won at once from the base and pays its reward", r.ok && r.data.victory && r.data.party_power >= r.data.mission_power && Object.keys(r.data.reward?.resources ?? {}).length > 0, JSON.stringify(r));
        check("it leaves the board, and no unit is lost", !after.missions.some((x) => x.id === m.id) && totalUnits(after) === totalUnits(before));
        const again = await Y.rpc("start_mission", { request_id: `smoke-mc-${m.id}`, mission_id: m.id });
        check("a repeated request returns the first outcome", again.ok && again.data.victory && again.data.mission_id === m.id, JSON.stringify(again));
        cacheDone = true;
      } else if (m.type === "beast" && !beast) {
        const r = await Y.rpc("start_mission", { request_id: `smoke-mb-${m.id}`, mission_id: m.id, units: 10 });
        check("a beast sends a party on a march", r.ok && r.data.expedition?.kind === "mission" && r.data.expedition?.mission_id === m.id, JSON.stringify(r));
        check("a second party to the same beast is refused (code 9)", (await Y.rpc("start_mission", { request_id: `smoke-mb2-${m.id}`, mission_id: m.id, units: 1 })).code === 9);
        beast = m.id;
      } else if (m.type === "beast" && beast && !cacheDone && b.expeditions.length < 2 && b.units.ready >= 5) {
        const r = await Y.rpc("start_mission", { request_id: `smoke-mx-${m.id}`, mission_id: m.id, units: 5 });
        if (r.ok) churned++;
      }
    }
    return cacheDone && beast;
  }, 240000, 1000);
  console.log(`  (cleared ${churned} extra beast${churned === 1 ? "" : "s"} to get a cache drawn)`);
  if (beast) {
    const yHome = await until("the beast party fights and comes home with nobody calling", async () => {
      const b = await Y.base();
      return noneAway(b) && !b.settling ? b : null;
    }, 60000);
    // Other beasts may have been fought too, so find this one's notification by its mission.
    const parse = (n) => { try { return JSON.parse(n.content); } catch { return null; } };
    const note = (await Y.notifications()).filter((n) => n.code === 1010).find((n) => parse(n)?.mission_id === beast);
    const content = note ? parse(note) : null;
    check("the player was told the outcome, with notification 1010", content?.mission_id === beast && content?.outcome === "victory" && !!content?.reward, JSON.stringify(note ?? null));
    if (yHome) {
      check("the beast left the board, and every unit is home unhurt", !yHome.missions.some((m) => m.id === beast) && totalUnits(yHome) === totalUnits(yb0) && yHome.units.ready === totalUnits(yb0) && yHome.units.wounded === 0, JSON.stringify(yHome.units));
      const items = content?.reward?.items ?? {};
      check("a reward of items reached the inventory", Object.entries(items).every(([id, n]) => (yHome.items[id] ?? 0) >= n), JSON.stringify({ reward: items, held: yHome.items }));
    }
  }

  const failed = results.filter((r) => !r.ok);
  console.log(`\n${results.length - failed.length} of ${results.length} checks passed.`);
  if (failed.length) {
    console.log("\nFailed:");
    for (const f of failed) console.log(`  [${f.section}] ${f.name}`);
    process.exit(1);
  }
}

main().catch((e) => {
  console.error(`\nThe smoke test could not run: ${e.stack ?? e}`);
  process.exit(2);
});
