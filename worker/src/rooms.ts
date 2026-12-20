// The rooms HTTP routes: make a room, open its socket, read an async room's
// results. Workers-only: every route talks to a binding or D1.
//
// The socket route is the one route without the client header, because a
// browser cannot send headers on a WebSocket. Its version check happens in
// hello instead.

import { KEY_PATTERN, isCode, randomCode, sha256hex } from "./codes.ts";
import { flag } from "./flags.ts";
import { error, json, readJSON } from "./http.ts";
import { allowed } from "./limits.ts";
import { rank } from "./room/rank.ts";
import type { RankEntry } from "./room/protocol.ts";

interface CreateBody {
  mode: unknown;
  length: unknown;
  autoStart: unknown;
}

export async function createRoomRoute(request: Request, env: Env): Promise<Response> {
  if (!(await allowed(env.RL_WRITE, request))) return error(429, "rate_limited");
  const body = await readJSON(request, 4096);
  if (!body.ok) return body.response;
  const opts = body.value as CreateBody;

  if (opts.mode !== "live" && opts.mode !== "async") {
    return error(400, "bad_request", "mode must be live or async");
  }
  if (opts.length !== 4 && opts.length !== 5 && opts.length !== 6) {
    return error(400, "bad_request", "length must be 4, 5 or 6");
  }
  let autoStart = false;
  if (opts.autoStart !== undefined) {
    if (typeof opts.autoStart !== "boolean") {
      return error(400, "bad_request", "autoStart must be true or false");
    }
    autoStart = opts.autoStart;
  }
  // An any-time room has no host and nothing to wait for.
  if (opts.mode === "async") autoStart = false;

  // Codes are drawn until one is free. Five tries is the cap: a million-code
  // space means the next try is worse odds than the deploy being unlucky.
  for (let attempt = 0; attempt < 5; attempt++) {
    const code = randomCode();
    const stub = env.ROOMS.get(env.ROOMS.idFromName(code));
    const res = await stub.fetch(new Request("https://room/init", {
      method: "POST",
      body: JSON.stringify({ code, mode: opts.mode, length: opts.length, autoStart }),
    }));
    if (res.status === 201) {
      const made = await res.json() as { key: string };
      return json(201, { code, key: made.key, seat: 1 });
    }
    await cancelBody(res);
    if (res.status !== 409) break;
  }
  return error(500, "server");
}

export async function socketRoute(request: Request, env: Env, code: string): Promise<Response> {
  if (!isCode(code)) return error(404, "not_found");
  if (!flag(env.FEATURE_ROOMS)) return error(503, "unavailable");
  if (!(await allowed(env.RL_JOIN, request))) return error(429, "rate_limited");
  if ((request.headers.get("Upgrade") ?? "").toLowerCase() !== "websocket") {
    return error(426, "upgrade_required");
  }
  // Everything from here is the Durable Object for this code.
  return env.ROOMS.get(env.ROOMS.idFromName(code)).fetch(request);
}

export async function resultsRoute(request: Request, env: Env, code: string): Promise<Response> {
  if (!isCode(code)) return error(404, "not_found");
  if (!(await allowed(env.RL_READ, request))) return error(429, "rate_limited");

  const authorization = request.headers.get("Authorization") ?? "";
  if (!authorization.startsWith("Bearer ")) return error(401, "unauthorized");
  const key = authorization.slice("Bearer ".length);
  if (!KEY_PATTERN.test(key)) return error(401, "unauthorized");

  const now = Date.now();
  const keyHash = await sha256hex(key);
  // One query does all three jobs the route used to give three round trips:
  // the room must exist and be unexpired, the reader must own a finished seat
  // (mine = 1), and the ranking comes back in the same rows. A LEFT JOIN keeps
  // a room with no finished seats distinguishable from a missing room.
  const rows = await env.DB
    .prepare(
      "SELECT a.answer, r.seat, r.name, r.solved, r.guesses, r.elapsed_ms, r.rows, " +
        "(r.key_hash = ?3) AS mine " +
        "FROM async_rooms a LEFT JOIN async_results r ON r.code = a.code " +
        "WHERE a.code = ?1 AND a.expires_at > ?2",
    )
    .bind(code, now, keyHash)
    .all<{ answer: string; seat: number | null; name: string | null; solved: number | null; guesses: number | null; elapsed_ms: number | null; rows: string | null; mine: number | null }>();
  if (rows.results.length === 0) return error(404, "not_found");
  if (!rows.results.some((r) => r.mine === 1)) return error(403, "forbidden");

  const entries: RankEntry[] = rows.results
    .filter((r) => r.seat !== null)
    .map((r) => ({
      seat: r.seat as number,
      name: r.name as string,
      solved: r.solved === 1,
      guesses: r.guesses as number,
      elapsedMs: r.elapsed_ms as number,
      rows: JSON.parse(r.rows as string) as number[][],
    }));
  return json(200, { word: rows.results[0].answer, ranking: rank(entries) });
}

async function cancelBody(res: Response): Promise<void> {
  try {
    await res.body?.cancel();
  } catch {
    // A body that is already gone is not a failure.
  }
}
